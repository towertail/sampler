package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/towertail/sampler/internal/collect"
	"github.com/towertail/sampler/internal/daemon"
	"github.com/towertail/sampler/pkg/schema"
)

const nfsResetMsg = "nfs: mirror mount of OrbStack:/docker/volumes/2c894cfb1f4f4230b8dadd14fe4a196d4ee6299c645016ca66bef36a49d706d9 on /Users/x/OrbStack/docker/volumes/2c894cfb1f4f4230b8dadd14fe4a196d4ee6299c645016ca66bef36a49d706d9 failed (54)"

func nfsLogLine(ts time.Time) []byte {
	b, _ := json.Marshal(map[string]string{
		"timestamp":    ts.Format("2006-01-02 15:04:05.000000-0700"),
		"eventMessage": nfsResetMsg,
	})
	return b
}

// nfsTestHome sets a temp state folder and a log reader that counts its calls.
func nfsTestHome(t *testing.T) (daemon.Home, *atomic.Int32) {
	t.Helper()
	home := daemon.NewHome(filepath.Join(t.TempDir(), ".towertail"))
	oldHome, oldRead, oldSup := nfsStateHome, readNFSLog, nfsLogSupported
	t.Cleanup(func() { nfsStateHome, readNFSLog, nfsLogSupported = oldHome, oldRead, oldSup })
	nfsStateHome = func() daemon.Home { return home }
	nfsLogSupported = true
	reads := &atomic.Int32{}
	readNFSLog = func(_ context.Context, _ time.Time, sink collect.NFSLogSink) (time.Time, error) {
		reads.Add(1)
		return time.Now(), nil
	}
	return home, reads
}

func nfsCollectors(s schema.Sample) map[string]schema.CollectorRun {
	got := map[string]schema.CollectorRun{}
	for _, c := range s.Health.Sampler.Collectors {
		got[c.Name] = c
	}
	return got
}

func TestBuildSampleNFSBlock(t *testing.T) {
	nfsTestHome(t)
	old := startNFSLog
	t.Cleanup(func() { startNFSLog = old })
	startNFSLog = func(_ context.Context, sink collect.NFSLogSink) (*collect.NFSLog, error) {
		sink.SetLogRunning(true)
		sink.ObserveLog(nfsLogLine(time.Now().Add(-3 * time.Minute)))
		return &collect.NFSLog{}, nil
	}
	opts := options{noNet: true, noDisk: true, noProc: true, noPorts: true, noDocker: true}
	smp := newSampler(opts, nil, true)
	defer smp.close()
	s := smp.build(50*time.Millisecond, false)
	if s.Health == nil || s.Health.NFS == nil {
		t.Fatalf("health = %+v, want an nfs block", s.Health)
	}
	nfs := s.Health.NFS
	if !nfs.Log {
		t.Error("nfs.log is false")
	}
	var orb *schema.NFSSource
	for i := range nfs.Sources {
		if nfs.Sources[i].Source == schema.NFSSourceOrbStack {
			orb = &nfs.Sources[i]
		}
	}
	if orb == nil || orb.ResetsPerH != 6 || orb.MountsPerH < 6 {
		t.Errorf("sources = %+v, want OrbStack with 6 resets", nfs.Sources)
	}
	got := nfsCollectors(s)
	if c := got["nfs_mounts"]; c.Tier != 1 || c.Result != schema.RunOK {
		t.Errorf("nfs_mounts = %+v", c)
	}
	if c := got["nfs_log"]; c.Tier != 2 || c.Result != schema.RunOK {
		t.Errorf("nfs_log = %+v", c)
	}
}

func TestBuildSampleNFSOff(t *testing.T) {
	nfsTestHome(t)
	opts := options{noNet: true, noDisk: true, noProc: true, noPorts: true, noDocker: true, noHealth: true}
	smp := newSampler(opts, nil, true)
	defer smp.close()
	if s := smp.build(50*time.Millisecond, false); s.Health != nil {
		t.Errorf("health = %+v with noHealth", s.Health)
	}
}

func TestSamplerCloseSavesState(t *testing.T) {
	home, _ := nfsTestHome(t)
	opts := options{noNet: true, noDisk: true, noProc: true, noPorts: true, noDocker: true, noNFSLog: true}

	stream := newSampler(opts, nil, true)
	stream.build(50*time.Millisecond, false)
	stream.close()
	if _, err := os.Stat(home.NFSStatePath()); err == nil {
		t.Fatal("stream mode wrote the state")
	}

	once := newSampler(opts, nil, false)
	once.build(50*time.Millisecond, false)
	once.close()
	st, err := os.Stat(home.NFSStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", st.Mode().Perm())
	}
	b, _ := os.ReadFile(home.NFSStatePath())
	if strings.Contains(string(b), "/Users") || strings.Contains(string(b), "/Volumes") {
		t.Errorf("state has a path: %s", b)
	}

	// The self-check saves nothing.
	other := daemon.NewHome(filepath.Join(t.TempDir(), ".towertail"))
	nfsStateHome = func() daemon.Home { return other }
	runSelfCheck(&strings.Builder{})
	if _, err := os.Stat(other.NFSStatePath()); err == nil {
		t.Error("self-check wrote the state")
	}
}

func TestRunOnceNoNFSLog(t *testing.T) {
	_, reads := nfsTestHome(t)
	s := runOnceSample(t, "--once", "--no-ports", "--no-proc", "--no-nfs-log")
	if got := reads.Load(); got != 0 {
		t.Errorf("log reads = %d with --no-nfs-log", got)
	}
	got := nfsCollectors(s)
	if got["nfs_log"].Result != schema.RunOff {
		t.Errorf("nfs_log = %+v, want off", got["nfs_log"])
	}
	if s.Health.NFS != nil && s.Health.NFS.Log {
		t.Errorf("nfs.log is true with --no-nfs-log")
	}
}

func TestRunOnceReadsLogEachMinute(t *testing.T) {
	_, reads := nfsTestHome(t)
	s := runOnceSample(t, "--once", "--no-ports", "--no-proc")
	if got := reads.Load(); got != 1 {
		t.Fatalf("log reads = %d, want 1", got)
	}
	if s.Health.NFS == nil || !s.Health.NFS.Log {
		t.Errorf("nfs = %+v, want log true", s.Health.NFS)
	}
	// The state of the first run holds the time of the read.
	runOnceSample(t, "--once", "--no-ports", "--no-proc")
	if got := reads.Load(); got != 1 {
		t.Errorf("log reads = %d after the second run, want 1", got)
	}
}

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/towertail/sampler/internal/daemon"
)

// panicsTestDir sets a folder with one recent panic report.
func panicsTestDir(t *testing.T) daemon.Home {
	t.Helper()
	body, err := os.ReadFile("../../internal/collect/testdata/panic-nfs.panic")
	if err != nil {
		t.Fatal(err)
	}
	// Move the panic time of the fixture to one hour ago.
	at := fmt.Sprintf("0x%x", time.Now().Add(-time.Hour).Unix())
	body = []byte(strings.Replace(string(body), "0x6b1f8c96", at, 1))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "panic-full-test.panic"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	home, _ := nfsTestHome(t)
	oldDir, oldSup := panicReportDir, panicsSupported
	t.Cleanup(func() { panicReportDir, panicsSupported = oldDir, oldSup })
	panicReportDir, panicsSupported = dir, true
	return home
}

func TestBuildSamplePanics(t *testing.T) {
	panicsTestDir(t)
	opts := options{noNet: true, noDisk: true, noProc: true, noPorts: true, noDocker: true, noNFSLog: true}
	smp := newSampler(opts, nil, true)
	defer smp.close()
	s := smp.build(50*time.Millisecond, false)
	c := s.Health.Crashes
	if c == nil || c.Panics7d != 1 || len(c.Panics) != 1 {
		t.Fatalf("crashes = %+v", c)
	}
	if c.Panics[0].Kext != "com.apple.filesystems.nfs" || c.Panics[0].File != "panic-full-test.panic" {
		t.Errorf("panic = %+v", c.Panics[0])
	}
	if got := nfsCollectors(s)["panics"]; got.Tier != 2 || got.Result != "ok" {
		t.Errorf("collector = %+v", got)
	}
}

func TestBuildSampleNoPanicsOffMac(t *testing.T) {
	panicsTestDir(t)
	panicsSupported = false
	opts := options{noNet: true, noDisk: true, noProc: true, noPorts: true, noDocker: true, noNFSLog: true}
	smp := newSampler(opts, nil, true)
	defer smp.close()
	s := smp.build(50*time.Millisecond, false)
	if s.Health.Crashes != nil {
		t.Errorf("crashes = %+v, want none", s.Health.Crashes)
	}
	if _, ok := nfsCollectors(s)["panics"]; ok {
		t.Error("panics collector recorded")
	}
}

func TestSamplerCloseSavesPanicsCache(t *testing.T) {
	home := panicsTestDir(t)
	opts := options{noNet: true, noDisk: true, noProc: true, noPorts: true, noDocker: true, noNFSLog: true}

	stream := newSampler(opts, nil, true)
	stream.build(50*time.Millisecond, false)
	stream.close()
	if _, err := os.Stat(home.PanicsCachePath()); err == nil {
		t.Fatal("stream mode wrote the cache")
	}

	once := newSampler(opts, nil, false)
	once.build(50*time.Millisecond, false)
	once.close()
	st, err := os.Stat(home.PanicsCachePath())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", st.Mode().Perm())
	}

	// A new run loads the cache and keeps the count.
	next := newSampler(opts, nil, false)
	defer next.close()
	s := next.build(50*time.Millisecond, false)
	if s.Health.Crashes == nil || s.Health.Crashes.Panics7d != 1 {
		t.Errorf("crashes = %+v", s.Health.Crashes)
	}
}

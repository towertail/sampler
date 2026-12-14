package collect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v4/disk"

	"github.com/towertail/sampler/pkg/schema"
)

const (
	volMsg  = "nfs: mirror mount of OrbStack:/docker/volumes/2c894cfb1f4f4230b8dadd14fe4a196d4ee6299c645016ca66bef36a49d706d9 on /Users/x/OrbStack/docker/volumes/2c894cfb1f4f4230b8dadd14fe4a196d4ee6299c645016ca66bef36a49d706d9 failed (54)"
	imgMsg  = "nfs: mirror mount of OrbStack:/docker/images/dce-server:dev on /Users/x/OrbStack/docker/images/dce-server:dev failed (32)"
	failMsg = "nfs: mirror mount of nas:/export on /Volumes/nas failed (2)"
	// The real log has no sample of this message. The text follows the NFS client source.
	notRespMsg = "nfs server nas:/export: not responding"
	resolveMsg = "nfs trigger RESOLVE: error 54, last 0 nameiop 2, seq 274 [name 2c894cfb1f4f4230b8dadd14fe4a196d4ee6299c645016ca66bef36a49d706d9, np 0x0, inode 988]"
)

func TestNFSSource(t *testing.T) {
	cases := []struct {
		device, fstype string
		want           string
		ok             bool
	}{
		{"OrbStack:/docker/volumes/x", "nfs", "OrbStack", true},
		{"OrbStack:/docker/volumes/x", "", "OrbStack", true},
		{"nas:/export", "nfs", "nas", true},
		{"nas.local:/export/a:b", "nfs4", "nas.local", true},
		{"[fe80::1]:/export", "nfs", "[fe80::1]", true},
		{"nas", "nfs", "nfs", true},
		{"/dev/disk1", "apfs", "", false},
		{"//user@nas/share", "smbfs", "", false},
	}
	for _, c := range cases {
		got, ok := nfsSource(c.device, c.fstype)
		if got != c.want || ok != c.ok {
			t.Errorf("nfsSource(%q, %q) = %q, %v; want %q, %v", c.device, c.fstype, got, ok, c.want, c.ok)
		}
	}
}

func TestParseNFSLog(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want nfsEvent
		ok   bool
	}{
		{"reset 54", volMsg, nfsEvent{"OrbStack", nfsReset}, true},
		{"reset 32", imgMsg, nfsEvent{"OrbStack", nfsReset}, true},
		{"other error", failMsg, nfsEvent{"nas", nfsMountFailed}, true},
		{"not responding", notRespMsg, nfsEvent{"nas", nfsNotResponding}, true},
		{"resolve line", resolveMsg, nfsEvent{}, false},
		{"other text", "nfs trigger REARM: unresolved, seq 2410 [name af2a, np 0x0, inode 83]", nfsEvent{}, false},
	}
	for _, c := range cases {
		got, ok := parseNFSLog(c.msg)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: got %+v, %v; want %+v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func logLine(ts time.Time, msg string) []byte {
	b, _ := json.Marshal(map[string]any{
		"timestamp":    ts.Format("2006-01-02 15:04:05.000000-0700"),
		"eventMessage": msg,
		"processID":    0,
	})
	return b
}

func orbMounts(n int) []disk.PartitionStat {
	var parts []disk.PartitionStat
	for i := range n {
		parts = append(parts, disk.PartitionStat{
			Device:     fmt.Sprintf("OrbStack:/docker/volumes/v%d", i),
			Mountpoint: fmt.Sprintf("/Users/x/OrbStack/docker/volumes/v%d", i),
			Fstype:     "nfs",
		})
	}
	return parts
}

func sourceOf(t *testing.T, info *schema.NFSInfo, name string) schema.NFSSource {
	t.Helper()
	if info == nil {
		t.Fatal("info is nil")
	}
	for _, s := range info.Sources {
		if s.Source == name {
			return s
		}
	}
	t.Fatalf("no source %q in %+v", name, info)
	return schema.NFSSource{}
}

var t0 = time.Date(2026, 12, 14, 12, 0, 30, 0, time.UTC)

func TestNFSActivityDiff(t *testing.T) {
	a := NewNFSActivity()
	a.ObserveMounts(orbMounts(10), t0)
	// The first call sets the base only.
	if got := sourceOf(t, a.Info(t0.Add(2*time.Minute)), "OrbStack").MountsPerH; got != 0 {
		t.Fatalf("first call counted %d", got)
	}
	more := append(orbMounts(10), orbMounts(35)[10:]...)
	a.ObserveMounts(more, t0.Add(time.Minute))
	got := sourceOf(t, a.Info(t0.Add(2*time.Minute)), "OrbStack").MountsPerH
	if got != 25*6 {
		t.Errorf("mounts_per_h = %d, want %d", got, 25*6)
	}
	// The same table adds nothing.
	a.ObserveMounts(more, t0.Add(time.Minute+10*time.Second))
	if got := sourceOf(t, a.Info(t0.Add(2*time.Minute)), "OrbStack").MountsPerH; got != 25*6 {
		t.Errorf("mounts_per_h = %d after the same table", got)
	}
}

func TestNFSActivityRate(t *testing.T) {
	a := NewNFSActivity()
	a.ObserveMounts(orbMounts(1), t0)
	a.ObserveMounts(orbMounts(13), t0.Add(time.Minute)) // 12 mounts in minute 12:01

	// The current minute does not count, and the window is 60 s.
	info := a.Info(t0.Add(time.Minute + 20*time.Second))
	if got := sourceOf(t, info, "OrbStack").MountsPerH; got != 0 {
		t.Errorf("current minute counted: %d", got)
	}
	if info.WindowS != 60 {
		t.Errorf("window_s = %d, want 60", info.WindowS)
	}

	// Log events count with their own time.
	for range 5 {
		a.ObserveLog(logLine(t0.Add(2*time.Minute), volMsg))
	}
	a.ObserveLog(logLine(t0.Add(2*time.Minute), failMsg))
	a.ObserveLog(logLine(t0.Add(2*time.Minute), notRespMsg))
	a.ObserveLog(logLine(t0.Add(2*time.Minute), resolveMsg))
	info = a.Info(t0.Add(3*time.Minute + time.Second))
	orb := sourceOf(t, info, "OrbStack")
	if orb.MountsPerH != (12+5)*6 || orb.ResetsPerH != 5*6 {
		t.Errorf("orb = %+v, want mounts %d resets %d", orb, 17*6, 30)
	}
	nas := sourceOf(t, info, "nas")
	if nas.MountsPerH != 6 || nas.ResetsPerH != 0 || nas.NotRespondingPerH != 6 {
		t.Errorf("nas = %+v", nas)
	}
	if info.WindowS != 180 {
		t.Errorf("window_s = %d, want 180", info.WindowS)
	}

	// After 10 full minutes the events drop out, and the window is full.
	info = a.Info(t0.Add(15 * time.Minute))
	orb = sourceOf(t, info, "OrbStack")
	if orb.MountsPerH != 0 || orb.ResetsPerH != 0 {
		t.Errorf("old events counted: %+v", orb)
	}
	if info.WindowS != 600 {
		t.Errorf("window_s = %d, want 600", info.WindowS)
	}
}

func TestNFSActivityInfoNil(t *testing.T) {
	a := NewNFSActivity()
	a.ObserveMounts([]disk.PartitionStat{{Device: "/dev/disk1", Fstype: "apfs", Mountpoint: "/"}}, t0)
	if info := a.Info(t0); info != nil {
		t.Errorf("info = %+v, want nil", info)
	}
	a.SetLogRunning(true)
	if info := a.Info(t0); info == nil || !info.Log || len(info.Sources) != 0 {
		t.Errorf("info = %+v, want log with no source", info)
	}
	a.SetLogRunning(false)
	if info := a.Info(time.Now().Add(time.Minute)); info == nil || !info.Log {
		t.Errorf("log stays true for the window: %+v", info)
	}
	if info := a.Info(time.Now().Add(11 * time.Minute)); info != nil {
		t.Errorf("info = %+v after the window, want nil", info)
	}
}

func TestNFSActivitySaveLoad(t *testing.T) {
	a := NewNFSActivity()
	a.now = func() time.Time { return t0.Add(90 * time.Second) }
	a.ObserveMounts(orbMounts(3), t0)
	a.ObserveMounts(orbMounts(8), t0.Add(time.Minute))
	a.ObserveLog(logLine(t0.Add(time.Minute), failMsg))
	var buf bytes.Buffer
	if err := a.Save(&buf); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"/Users", "/docker", "volumes", "OrbStack:", "/export", "/Volumes"} {
		if strings.Contains(buf.String(), bad) {
			t.Errorf("state has %q: %s", bad, buf.String())
		}
	}

	b := NewNFSActivity()
	if err := b.Load(bytes.NewReader(buf.Bytes()), t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// The mount set is the base: only the 2 new mounts count.
	b.ObserveMounts(orbMounts(10), t0.Add(2*time.Minute))
	info := b.Info(t0.Add(3*time.Minute + time.Second))
	if got := sourceOf(t, info, "OrbStack").MountsPerH; got != (5+2)*6 {
		t.Errorf("mounts_per_h = %d, want %d", got, 7*6)
	}
	if got := sourceOf(t, info, "nas").MountsPerH; got != 6 {
		t.Errorf("nas mounts_per_h = %d, want 6", got)
	}

	// A state older than 10 min gives no base and no buckets.
	c := NewNFSActivity()
	late := t0.Add(12 * time.Minute)
	if err := c.Load(bytes.NewReader(buf.Bytes()), late); err != nil {
		t.Fatal(err)
	}
	c.ObserveMounts(orbMounts(50), late)
	info = c.Info(late.Add(2 * time.Minute))
	if got := sourceOf(t, info, "OrbStack").MountsPerH; got != 0 {
		t.Errorf("old state gave a base: %d", got)
	}
	if info.WindowS != 120 {
		t.Errorf("window_s = %d, want 120", info.WindowS)
	}
	if err := NewNFSActivity().Load(strings.NewReader("{"), t0); err == nil {
		t.Error("bad JSON: want an error")
	}
}

func TestNFSLogDue(t *testing.T) {
	a := NewNFSActivity()
	since, ok := a.LogDue(t0)
	if !ok || !since.Equal(t0.Add(-10*time.Minute)) {
		t.Fatalf("first: %v, %v", since, ok)
	}
	if _, ok := a.LogDue(t0.Add(30 * time.Second)); ok {
		t.Error("due again after 30 s")
	}
	last := t0.Add(-time.Second)
	a.LogDone(since, last, true)
	since, ok = a.LogDue(t0.Add(time.Minute))
	if !ok || !since.Equal(t0.Add(-nfsLogOverlap)) {
		t.Errorf("second: %v, %v", since, ok)
	}
	// A line at or before the last read time counts one time only.
	a.ObserveLog(logLine(last, volMsg))
	a.ObserveLog(logLine(last.Add(time.Second), volMsg))
	info := a.Info(t0.Add(2 * time.Minute))
	if got := sourceOf(t, info, "OrbStack").ResetsPerH; got != 6 {
		t.Errorf("resets_per_h = %d, want 6", got)
	}
	if !info.Log {
		t.Error("log is false after a read")
	}
}

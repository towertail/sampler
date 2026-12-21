package collect

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func openFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/panic-nfs.panic")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParsePanic(t *testing.T) {
	rep, err := parsePanic(bytes.NewReader(openFixture(t)))
	if err != nil {
		t.Fatal(err)
	}
	if rep.TS != "2026-12-14T06:28:38.000Z" {
		t.Errorf("ts = %s", rep.TS)
	}
	// Calendar 0x6b1f8c96 minus Boot 0x6b186df8.
	if rep.UptimeS != 0x6b1f8c96-0x6b186df8 {
		t.Errorf("uptime = %d", rep.UptimeS)
	}
	if want := "Some one has grabbed a ref 1 state flags = 0x80004700 @nfs_vfsops.c:4912"; rep.Message != want {
		t.Errorf("message = %q", rep.Message)
	}
	if rep.Kext != "com.apple.filesystems.nfs" {
		t.Errorf("kext = %q", rep.Kext)
	}
	if rep.OSVersion != "macOS 15.7.3 (24G419)" {
		t.Errorf("os_version = %q", rep.OSVersion)
	}
	if rep.Incident != "3D5DFC5C-7423-4A6A-9CE6-8245A1FEE2C1" {
		t.Errorf("incident = %q", rep.Incident)
	}
}

func TestParsePanicNotPanic(t *testing.T) {
	in := `{"bug_type":"309","os_version":"macOS 15"}` + "\n" + `{"panicString":"x"}`
	if _, err := parsePanic(strings.NewReader(in)); !errors.Is(err, errNotPanic) {
		t.Errorf("err = %v, want errNotPanic", err)
	}
	if _, err := parsePanic(strings.NewReader("plain text\n")); !errors.Is(err, errNotPanic) {
		t.Errorf("err = %v, want errNotPanic", err)
	}
}

func TestParsePanicNoString(t *testing.T) {
	in := `{"bug_type":"210"}` + "\n" + `{"build":"x"}`
	if _, err := parsePanic(strings.NewReader(in)); !errors.Is(err, errNoPanicString) {
		t.Errorf("err = %v, want errNoPanicString", err)
	}
}

func TestPanicMessage(t *testing.T) {
	tests := map[string]string{
		`panic(cpu 0 caller 0x1): Kernel trap at 0x2, type 14=page fault` + "\nrest": "Kernel trap at 0x2, type 14=page fault",
		`panic(cpu 0 caller 0x1): "bad" @f.c:9` + "\nrest":                           "bad @f.c:9",
		strings.Repeat("a", 300): strings.Repeat("a", 200),
	}
	for in, want := range tests {
		if got := panicMessage(in); got != want {
			t.Errorf("panicMessage(%q) = %q, want %q", in, got, want)
		}
	}
}

// panicTestNow is the clock of the panic tests. The file times are
// relative to it, so that the tests do not depend on the date.
var panicTestNow = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

func writePanic(t *testing.T, dir, name string, age time.Duration, body []byte) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
	mt := panicTestNow.Add(-age)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func TestPanicReportsCollect(t *testing.T) {
	dir := t.TempDir()
	body := openFixture(t)
	// The panic time of the fixture is 2026-12-14T06:28:38Z.
	now := panicTestNow
	writePanic(t, dir, "a.panic", time.Hour, body)
	writePanic(t, dir, "old.panic", 9*24*time.Hour, body)
	writePanic(t, dir, ".contents.panic", time.Hour, []byte(`{"panic_string":"x"}`))
	writePanic(t, dir, "other.ips", time.Hour, body)
	writePanic(t, dir, "bad.panic", time.Hour, []byte("{"))

	p := NewPanicReports(dir, func() time.Time { return now })
	info, errs := p.Collect(context.Background())
	if info.Panics7d != 1 || len(info.Panics) != 1 || info.Error != "" {
		t.Fatalf("info = %+v", info)
	}
	if info.Panics[0].File != "a.panic" || info.Panics[0].Kext != "com.apple.filesystems.nfs" {
		t.Errorf("panic = %+v", info.Panics[0])
	}
	if len(errs) != 0 {
		t.Errorf("errs = %v, want none for a file that is not a report", errs)
	}

	// The cache stops a second parse: a changed body of the same size does not count.
	writePanic(t, dir, "a.panic", time.Hour, bytes.ReplaceAll(body, []byte("nfs_vfsops"), []byte("xxx_vfsops")))
	info, _ = p.Collect(context.Background())
	if info.Panics7d != 1 || !strings.Contains(info.Panics[0].Message, "nfs_vfsops") {
		t.Errorf("second run parsed again: %+v", info.Panics)
	}

	// The panic is 8 days old on the day that follows.
	p.now = func() time.Time { return now.Add(7 * 24 * time.Hour) }
	if info, _ = p.Collect(context.Background()); info.Panics7d != 0 {
		t.Errorf("panics_7d = %d, want 0 after 7 days", info.Panics7d)
	}
}

func TestPanicReportsSaveLoad(t *testing.T) {
	dir := t.TempDir()
	now := panicTestNow
	writePanic(t, dir, "a.panic", time.Hour, openFixture(t))
	p := NewPanicReports(dir, func() time.Time { return now })
	p.Collect(context.Background())
	var buf bytes.Buffer
	if err := p.Save(&buf); err != nil {
		t.Fatal(err)
	}

	// An unreadable body is not parsed again: the loaded cache answers.
	writePanic(t, dir, "a.panic", time.Hour, bytes.Repeat([]byte("x"), len(openFixture(t))))
	q := NewPanicReports(dir, func() time.Time { return now })
	if err := q.Load(&buf); err != nil {
		t.Fatal(err)
	}
	info, errs := q.Collect(context.Background())
	if info.Panics7d != 1 || len(errs) != 0 {
		t.Errorf("info = %+v, errs = %v", info, errs)
	}
}

func TestPanicReportsNoAccess(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("folder modes do not apply")
	}
	dir := filepath.Join(t.TempDir(), "reports")
	if err := os.Mkdir(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	info, errs := NewPanicReports(dir, nil).Collect(context.Background())
	if info.Error != "permission denied" || len(errs) != 0 {
		t.Errorf("info = %+v, errs = %v", info, errs)
	}
}

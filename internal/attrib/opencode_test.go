package attrib

import (
	"testing"
	"testing/fstest"
	"time"
)

func TestOpenCodeMatch(t *testing.T) {
	o := NewOpenCode(nil)
	for name, want := range map[string]bool{
		"opencode": true, "opencode.exe": true, "opencode-helper": false, "open": false,
	} {
		if got := o.Match(testProc(1, 1, name, "")); got != want {
			t.Errorf("Match(%s) = %v, want %v", name, got, want)
		}
	}
}

func TestOpenCodeSession(t *testing.T) {
	o := NewOpenCode(nil)
	a := o.Session(testProc(1, 1, "opencode", "", "opencode", "run", "-m", "p/m", "go"), nil)
	if !a.Headless || a.Model != "p/m" {
		t.Errorf("run: %+v", a)
	}
	if a := o.Session(testProc(1, 1, "opencode", "", "opencode", "--model", "p/m"), nil); a.Headless || a.Model != "p/m" {
		t.Errorf("tui: %+v", a)
	}
}

func TestOpenCodeDetail(t *testing.T) {
	mt := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	dir := ".local/share/opencode/storage/session/p1/"
	home := fstest.MapFS{
		dir + "ses_a.json": {Data: []byte(`{"id":"ses_a","directory":"/a","title":"Fix the tests","version":"1.2.3"}`), ModTime: mt},
		dir + "ses_b.json": {Data: []byte(`{"id":"ses_b","directory":"/b","title":"New session - 2026-12-01T17:00:00Z"}`), ModTime: mt},
		dir + "ses_c.json": {Data: []byte(`{"id":"ses_c","directory":"/c","title":"Old"}`), ModTime: mt.Add(-24 * time.Hour)},
	}
	o := NewOpenCode(home)
	start := mt.Add(-time.Hour).UnixMilli()
	got := o.Detail(t.Context(), Agent{StartMS: start, Cwd: "/a"})
	if got.SessionID != "ses_a" || got.Title != "Fix the tests" || got.Version != "1.2.3" {
		t.Errorf("/a: %+v", got)
	}
	if got := o.Detail(t.Context(), Agent{StartMS: start, Cwd: "/b"}); got.SessionID != "ses_b" || got.Title != "" {
		t.Errorf("/b placeholder title: %+v", got)
	}
	in := Agent{StartMS: start, Cwd: "/c"}
	if got := o.Detail(t.Context(), in); got != in {
		t.Errorf("/c older than the process: %+v", got)
	}
}

func TestOpenCodeDetailNoStore(t *testing.T) {
	in := Agent{StartMS: 1000, Cwd: "/a"}
	if got := NewOpenCode(fstest.MapFS{}).Detail(t.Context(), in); got != in {
		t.Errorf("Detail = %+v", got)
	}
}

package attrib

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

const codexStart = int64(1_796_140_800_000)

func newTestCodex(home fstest.MapFS) *Codex {
	c := NewCodex(home)
	c.now = func() time.Time { return time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC) }
	return c
}

func TestCodexMatch(t *testing.T) {
	c := NewCodex(nil)
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"codex", nil, true},
		{"node", []string{"node", "/x/@openai/codex/bin/codex.js"}, true},
		{"node", []string{"node", "server.js"}, false},
		{"codex-helper", nil, false},
	}
	for _, tc := range cases {
		if got := c.Match(testProc(1, 1, tc.name, "", tc.args...)); got != tc.want {
			t.Errorf("Match(%s %v) = %v, want %v", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestCodexSession(t *testing.T) {
	c := NewCodex(nil)
	cases := []struct {
		args     []string
		model    string
		headless bool
	}{
		{[]string{"codex"}, "", false},
		{[]string{"codex", "-m", "gpt-5"}, "gpt-5", false},
		{[]string{"codex", "--model=o3", "exec", "go"}, "o3", true},
		{[]string{"codex", "-c", "exec=1", "app-server"}, "", true},
		{[]string{"codex", "-c", "exec", "fix it"}, "", false},
	}
	for _, tc := range cases {
		a := c.Session(testProc(1, 1, "codex", "", tc.args...), nil)
		if a.Model != tc.model || a.Headless != tc.headless {
			t.Errorf("%v: Model = %q, Headless = %v", tc.args, a.Model, a.Headless)
		}
	}
}

func TestCodexDetailNoStore(t *testing.T) {
	c := newTestCodex(fstest.MapFS{})
	in := Agent{Kind: "codex", PID: 5, StartMS: codexStart, Cwd: "/x", Model: "m"}
	if got := c.Detail(t.Context(), in); got != in {
		t.Errorf("Detail = %+v, want the same agent", got)
	}
}

func TestCodexDetailOtherLayout(t *testing.T) {
	home := fstest.MapFS{
		".codex/sessions/rollout-x.jsonl":            {Data: []byte("{}\n")},
		".codex/sessions/2026/12/01/other.jsonl":     {Data: []byte("{}\n"), ModTime: time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)},
		".codex/sessions/2026/12/01/rollout-bad.txt": {Data: []byte("{}\n")},
	}
	in := Agent{Kind: "codex", StartMS: codexStart, Cwd: "/x"}
	if got := newTestCodex(home).Detail(t.Context(), in); got != in {
		t.Errorf("Detail = %+v, want the same agent", got)
	}
}

func rollout(cwd, prompt string) *fstest.MapFile {
	meta := fmt.Sprintf(`{"type":"session_meta","payload":{"id":"x","cwd":%q,"cli_version":"0.9.9"}}`+"\n", cwd)
	user := fmt.Sprintf(`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":%q}]}}`+"\n", prompt)
	return &fstest.MapFile{Data: []byte(meta + user), ModTime: time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)}
}

func TestCodexDetailPicksByCwdAndMtime(t *testing.T) {
	const idA = "01a23340-67e7-79a2-9064-bdba3dd59766"
	const idB = "01a23341-67e7-79a2-9064-bdba3dd59766"
	newer := rollout("/b", "prompt b")
	newer.ModTime = time.Date(2026, 12, 1, 17, 30, 0, 0, time.UTC)
	stale := rollout("/a", "stale prompt")
	stale.ModTime = time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	home := fstest.MapFS{
		".codex/sessions/2026/12/01/rollout-2026-12-01T16-00-00-" + idA + ".jsonl": rollout("/a", "prompt a"),
		".codex/sessions/2026/12/01/rollout-2026-12-01T16-10-00-" + idB + ".jsonl": newer,
		".codex/sessions/2026/12/01/rollout-2026-12-01T10-00-00-" + idB + ".jsonl": stale,
	}
	c := newTestCodex(home)
	got := c.Detail(t.Context(), Agent{StartMS: codexStart, Cwd: "/a"})
	if got.SessionID != idA || got.Title != "prompt a" || got.Version != "0.9.9" {
		t.Errorf("cwd /a: %+v", got)
	}
	got = c.Detail(t.Context(), Agent{StartMS: codexStart, Cwd: "/b"})
	if got.SessionID != idB || got.Title != "prompt b" {
		t.Errorf("cwd /b: %+v", got)
	}
	got = c.Detail(t.Context(), Agent{StartMS: codexStart, Cwd: "/none"})
	if got.SessionID != "" {
		t.Errorf("cwd /none: %+v", got)
	}
}

func TestCodexTitleCut(t *testing.T) {
	long := strings.Repeat("é", 120)
	home := fstest.MapFS{
		".codex/sessions/2026/12/01/rollout-2026-12-01T16-00-00-01a23340-67e7-79a2-9064-bdba3dd59766.jsonl": rollout("/a", long+"\nsecond line"),
	}
	got := newTestCodex(home).Detail(t.Context(), Agent{StartMS: codexStart, Cwd: "/a"})
	if n := len([]rune(got.Title)); n != 80 {
		t.Errorf("title has %d runes, want 80", n)
	}
}

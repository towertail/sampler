package attrib

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"testing/fstest"
	"time"
)

func TestGeminiMatch(t *testing.T) {
	g := NewGemini(nil)
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"gemini", nil, true},
		{"node", []string{"node", "/x/node_modules/@google/gemini-cli/dist/index.js"}, true},
		{"node", []string{"node", "server.js"}, false},
		{"gemini-helper", nil, false},
	}
	for _, tc := range cases {
		if got := g.Match(testProc(1, 1, tc.name, "", tc.args...)); got != tc.want {
			t.Errorf("Match(%s %v) = %v, want %v", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestGeminiSession(t *testing.T) {
	g := NewGemini(nil)
	a := g.Session(testProc(1, 1, "gemini", "", "gemini", "-m", "pro", "-p", "go"), nil)
	if !a.Headless || a.Model != "pro" {
		t.Errorf("%+v", a)
	}
	if a := g.Session(testProc(1, 1, "gemini", "", "gemini"), nil); a.Headless {
		t.Error("TUI is headless")
	}
}

func TestGeminiDetail(t *testing.T) {
	mt := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	sum := sha256.Sum256([]byte("/a"))
	byHash := ".gemini/tmp/" + hex.EncodeToString(sum[:]) + "/chats/"
	home := fstest.MapFS{
		byHash + "session-1.jsonl": {ModTime: mt, Data: []byte(
			`{"sessionId":"sid-1","kind":"main"}` + "\n" +
				`{"$set":{"lastUpdated":"x"}}` + "\n" +
				`{"type":"user","content":[{"text":"First prompt\nmore"}]}` + "\n")},
		".gemini/tmp/named/.project_root": {Data: []byte("/b\n")},
		".gemini/tmp/named/chats/session-2.json": {ModTime: mt, Data: []byte(
			`{"sessionId":"sid-2","messages":[{"type":"gemini","content":"hi"},{"type":"user","content":"Old format prompt"}]}`)},
	}
	g := NewGemini(home)
	start := mt.Add(-time.Hour).UnixMilli()
	if got := g.Detail(t.Context(), Agent{StartMS: start, Cwd: "/a"}); got.SessionID != "sid-1" || got.Title != "First prompt" {
		t.Errorf("/a: %+v", got)
	}
	if got := g.Detail(t.Context(), Agent{StartMS: start, Cwd: "/b"}); got.SessionID != "sid-2" || got.Title != "Old format prompt" {
		t.Errorf("/b: %+v", got)
	}
	in := Agent{StartMS: start, Cwd: "/none"}
	if got := g.Detail(t.Context(), in); got != in {
		t.Errorf("/none: %+v", got)
	}
}

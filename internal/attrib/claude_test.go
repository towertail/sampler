package attrib

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/towertail/sampler/internal/proctree"
)

// testProc makes a Proc with a fixed argv and cwd.
func testProc(pid int32, startMS int64, name, cwd string, args ...string) Proc {
	return Proc{
		Entry: proctree.Entry{PID: pid, Name: name, StartMS: startMS, UID: testUID},
		args:  func() []string { return args },
		cwd:   func() string { return cwd },
	}
}

// recFS counts the opens and the bytes that tests read from ".jsonl" files.
type recFS struct {
	fs.FS
	mu    sync.Mutex
	opens []string
	read  atomic.Int64
}

func (r *recFS) Open(name string) (fs.File, error) {
	r.mu.Lock()
	r.opens = append(r.opens, name)
	r.mu.Unlock()
	f, err := r.FS.Open(name)
	if err != nil {
		return nil, err
	}
	return &recFile{File: f, r: r, count: strings.HasSuffix(name, ".jsonl")}, nil
}

type recFile struct {
	fs.File
	r     *recFS
	count bool
}

func (f *recFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	if f.count {
		f.r.read.Add(int64(n))
	}
	return n, err
}

func (f *recFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.(io.ReaderAt).ReadAt(p, off)
	if f.count {
		f.r.read.Add(int64(n))
	}
	return n, err
}

const (
	claudeSID   = "3f2c9e4a-1b7d-4c55-9a10-5d2e8f6b7c01"
	claudeCwd   = "/Users/f/a/.wt/b_c"
	claudeStart = int64(1_796_140_800_000)
)

var claudeRef = ".claude/projects/-Users-f-a--wt-b-c/" + claudeSID + ".jsonl"

func claudeSessionJSON(pid int32, kind string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(fmt.Sprintf(
		`{"pid":%d,"sessionId":%q,"cwd":%q,"startedAt":%d,"version":"2.1.333","kind":%q,"status":"busy","name":"x"}`,
		pid, claudeSID, claudeCwd, claudeStart+1200, kind))}
}

func claudeHome(transcript string, mtime time.Time) fstest.MapFS {
	return fstest.MapFS{
		".claude/sessions/62092.json": claudeSessionJSON(62092, "interactive"),
		claudeRef:                     {Data: []byte(transcript), ModTime: mtime},
	}
}

func claudeProc() Proc {
	return testProc(62092, claudeStart, "claude.exe", claudeCwd, "claude")
}

func titleRec(title string) string {
	return fmt.Sprintf(`{"type":"ai-title","aiTitle":%q,"sessionId":%q}`+"\n", title, claudeSID)
}

func assistantRec(model string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"model":%q,"role":"assistant","content":[{"type":"text","text":"reply"}]}}`+"\n", model)
}

func TestClaudeMatch(t *testing.T) {
	c := NewClaude(nil)
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"claude", nil, true},
		{"claude.exe", nil, true},
		{"node", []string{"node", "/x/node_modules/@anthropic-ai/claude-code/cli.js"}, true},
		{"bun", []string{"bun", "/x/claude-code/bin/claude.exe"}, true},
		{"node", []string{"node", `C:\x\claude-code\cli.js`}, true},
		{"node", []string{"node", "server.js"}, false},
		{"claude-helper", nil, false},
		{"zsh", []string{"zsh", "-c", "claude-code/cli.js"}, false},
	}
	for _, tc := range cases {
		if got := c.Match(testProc(1, 1, tc.name, "", tc.args...)); got != tc.want {
			t.Errorf("Match(%s %v) = %v, want %v", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestClaudeSessionFile(t *testing.T) {
	home := os.DirFS(filepath.Join("testdata", "agents", "claude", "home"))
	a := NewClaude(home).Session(testProc(62092, claudeStart, "claude.exe", "", "claude"), nil)
	if a.SessionID != claudeSID || a.Status != "busy" || a.Version != "2.1.333" || a.Headless {
		t.Errorf("agent = %+v", a)
	}
	if a.Cwd != "/Users/dev/a/.wt/b_c" {
		t.Errorf("Cwd = %q", a.Cwd)
	}
}

func TestClaudeSessionFileMismatch(t *testing.T) {
	home := claudeHome("", time.Time{})
	c := NewClaude(home)
	// The pid belongs to a newer process.
	if a := c.Session(testProc(62092, claudeStart+3_600_000, "claude.exe", claudeCwd, "claude"), nil); a.SessionID != "" {
		t.Errorf("start mismatch gave %+v", a)
	}
	// The file has another pid.
	home[".claude/sessions/62093.json"] = claudeSessionJSON(62092, "interactive")
	if a := c.Session(testProc(62093, claudeStart, "claude.exe", claudeCwd, "claude"), nil); a.SessionID != "" {
		t.Errorf("pid mismatch gave %+v", a)
	}
}

func TestClaudeProjectDir(t *testing.T) {
	cases := map[string]string{
		"/Users/f/a/.wt/b_c": "-Users-f-a--wt-b-c",
		`C:\Users\f`:         "C--Users-f",
		"/a/é/😀":             "-a---" + "--",
	}
	for cwd, want := range cases {
		if got := claudeProjectDir(cwd); got != want {
			t.Errorf("claudeProjectDir(%q) = %q, want %q", cwd, got, want)
		}
	}
}

func TestClaudeTitleLastRecord(t *testing.T) {
	tr := titleRec("one") + titleRec("two") + assistantRec("m") + titleRec("three") + `{"type":"user"}` + "\n"
	a := NewClaude(claudeHome(tr, time.Unix(1, 0))).Session(claudeProc(), nil)
	if a.Title != "three" || a.Ref != claudeRef {
		t.Errorf("Title = %q, Ref = %q", a.Title, a.Ref)
	}
}

func TestClaudeTitleNoTrailingNewline(t *testing.T) {
	tr := titleRec("one") + strings.TrimSuffix(titleRec("two"), "\n")
	if a := NewClaude(claudeHome(tr, time.Unix(1, 0))).Session(claudeProc(), nil); a.Title != "two" {
		t.Errorf("Title = %q", a.Title)
	}
}

func filler(n int) string {
	line := `{"type":"user","message":{"role":"user","content":"` + strings.Repeat("x", 990) + `"}}` + "\n"
	return strings.Repeat(line, n/len(line)+1)[:n/len(line)*len(line)]
}

func TestClaudeTitleTail(t *testing.T) {
	tr := filler(5_000_000) + titleRec("deep") + assistantRec("model-z") + filler(30_000)
	rec := &recFS{FS: claudeHome(tr, time.Unix(1, 0))}
	a := NewClaude(rec).Session(claudeProc(), nil)
	if a.Title != "deep" || a.Model != "model-z" {
		t.Errorf("Title = %q, Model = %q", a.Title, a.Model)
	}
	if n := rec.read.Load(); n > 64<<10 {
		t.Errorf("read %d bytes, want at most 64 KiB", n)
	}
}

func TestClaudeTitleReadCap(t *testing.T) {
	tr := titleRec("far") + filler(2_000_000)
	rec := &recFS{FS: claudeHome(tr, time.Unix(1, 0))}
	a := NewClaude(rec).Session(claudeProc(), nil)
	if a.Title != "" {
		t.Errorf("Title = %q, want empty beyond 1 MiB", a.Title)
	}
	if n := rec.read.Load(); n > 1<<20 {
		t.Errorf("read %d bytes, want at most 1 MiB", n)
	}
}

func TestClaudeTitleLongLine(t *testing.T) {
	big := `{"type":"assistant","message":{"model":"m-big","content":"` + strings.Repeat("y", 200_000) + `"}}` + "\n"
	tr := titleRec("before") + big
	a := NewClaude(claudeHome(tr, time.Unix(1, 0))).Session(claudeProc(), nil)
	if a.Title != "before" || a.Model != "m-big" {
		t.Errorf("Title = %q, Model = %q", a.Title, a.Model)
	}
}

func TestClaudeTitleIncremental(t *testing.T) {
	first := filler(300_000) + titleRec("old") + assistantRec("m1")
	home := claudeHome(first, time.Unix(1, 0))
	rec := &recFS{FS: home}
	c := NewClaude(rec)
	if a := c.Session(claudeProc(), nil); a.Title != "old" {
		t.Fatalf("Title = %q", a.Title)
	}
	add := titleRec("new")
	home[claudeRef] = &fstest.MapFile{Data: []byte(first + add), ModTime: time.Unix(2, 0)}
	rec.read.Store(0)
	a := c.Session(claudeProc(), nil)
	if a.Title != "new" || a.Model != "m1" {
		t.Errorf("Title = %q, Model = %q", a.Title, a.Model)
	}
	if n := rec.read.Load(); n != int64(len(add)) {
		t.Errorf("read %d bytes, want %d (the new bytes)", n, len(add))
	}
}

func TestClaudeTitleCachedBySizeAndMtime(t *testing.T) {
	home := claudeHome(titleRec("t1")+assistantRec("m1"), time.Unix(1, 0))
	home[".claude/sessions/62093.json"] = claudeSessionJSON(62093, "interactive")
	rec := &recFS{FS: home}
	c := NewClaude(rec)
	if a := c.Session(claudeProc(), nil); a.Title != "t1" {
		t.Fatalf("Title = %q", a.Title)
	}
	rec.read.Store(0)
	if a := c.Session(claudeProc(), nil); a.Title != "t1" || a.Model != "m1" {
		t.Errorf("Title = %q, Model = %q", a.Title, a.Model)
	}
	other := testProc(62093, claudeStart, "claude.exe", claudeCwd, "claude")
	if a := c.Session(other, nil); a.Title != "t1" {
		t.Errorf("new pid: Title = %q", a.Title)
	}
	if n := rec.read.Load(); n != 0 {
		t.Errorf("read %d bytes, want 0", n)
	}
	if len(c.tails) != 1 {
		t.Errorf("tails = %d, want one entry for the transcript", len(c.tails))
	}
}

func TestClaudeRewrittenTranscript(t *testing.T) {
	home := claudeHome(titleRec("long title before")+assistantRec("m1"), time.Unix(1, 0))
	c := NewClaude(home)
	c.Session(claudeProc(), nil)
	home[claudeRef] = &fstest.MapFile{Data: []byte(titleRec("b")), ModTime: time.Unix(2, 0)}
	a := c.Session(claudeProc(), nil)
	if a.Title != "b" || a.Model != "" {
		t.Errorf("Title = %q, Model = %q; a smaller file must give a full read", a.Title, a.Model)
	}
}

func TestClaudeModelFromLastAssistant(t *testing.T) {
	tr := assistantRec("model-a") + titleRec("t") + assistantRec("model-b") + `{"type":"user"}` + "\n" +
		`{"type":"assistant","isSidechain":true,"message":{"model":"model-side"}}` + "\n" +
		`{"type":"assistant","message":{"model":"<synthetic>"}}` + "\n"
	if a := NewClaude(claudeHome(tr, time.Unix(1, 0))).Session(claudeProc(), nil); a.Model != "model-b" {
		t.Errorf("Model = %q, want model-b", a.Model)
	}
	if a := NewClaude(claudeHome(titleRec("t"), time.Unix(1, 0))).Session(claudeProc(), nil); a.Model != "" {
		t.Errorf("Model = %q, want empty", a.Model)
	}
}

func TestClaudeKeepsNoContent(t *testing.T) {
	const marker = "SECRET-PROMPT-TEXT"
	tr := `{"type":"user","message":{"role":"user","content":"` + marker + `"}}` + "\n" +
		`{"type":"assistant","message":{"model":"m","content":[{"type":"text","text":"` + marker + `"}]}}` + "\n" +
		titleRec("ok")
	c := NewClaude(claudeHome(tr, time.Unix(1, 0)))
	a := c.Session(claudeProc(), nil)
	if a.Title != "ok" || a.Model != "m" {
		t.Fatalf("agent = %+v", a)
	}
	dump := fmt.Sprintf("%+v %+v", a, c.tails)
	if strings.Contains(dump, marker) {
		t.Errorf("agent or cache holds record content: %s", dump)
	}
}

func TestClaudeNeverOpensKeyFiles(t *testing.T) {
	home := claudeHome(titleRec("t"), time.Unix(1, 0))
	home[".claude/sessions/62092.afd0497182376094ac4005f35b62ef01f64f9354aeeb4b8c43617152f05e80a6.key"] = &fstest.MapFile{Data: []byte("key")}
	rec := &recFS{FS: home}
	c := NewClaude(rec)
	c.Session(claudeProc(), nil)
	c.Detail(t.Context(), Agent{PID: 62092})
	if len(rec.opens) == 0 {
		t.Fatal("no file opened")
	}
	for _, name := range rec.opens {
		if strings.HasSuffix(name, ".key") {
			t.Errorf("opened %s", name)
		}
	}
}

func TestClaudeHeadless(t *testing.T) {
	c := NewClaude(fstest.MapFS{})
	for _, args := range [][]string{{"claude", "-p", "x"}, {"claude", "--print", "x"}} {
		if a := c.Session(testProc(5, 1, "claude", "", args...), nil); !a.Headless {
			t.Errorf("%v: Headless = false", args)
		}
	}
	if a := c.Session(testProc(5, 1, "claude", "", "claude"), nil); a.Headless {
		t.Error("plain claude: Headless = true")
	}
	home := claudeHome("", time.Time{})
	home[".claude/sessions/62092.json"] = claudeSessionJSON(62092, "sdk-cli")
	if a := NewClaude(home).Session(claudeProc(), nil); !a.Headless {
		t.Error("kind sdk-cli: Headless = false")
	}
}

func TestClaudeNoSessionFile(t *testing.T) {
	a := NewClaude(fstest.MapFS{}).Session(claudeProc(), nil)
	if a.Kind != "claude" || a.SessionID != "" || a.Title != "" {
		t.Errorf("agent = %+v", a)
	}
}

func TestClaudeBadSessionID(t *testing.T) {
	home := claudeHome("", time.Time{})
	home[".claude/sessions/62092.json"] = &fstest.MapFile{Data: []byte(
		`{"pid":62092,"sessionId":"../../x","cwd":"/a","startedAt":0}`)}
	rec := &recFS{FS: home}
	if a := NewClaude(rec).Session(claudeProc(), nil); a.Ref != "" {
		t.Errorf("Ref = %q", a.Ref)
	}
}

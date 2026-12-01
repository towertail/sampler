package attrib

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	claudeChunk    = 64 << 10
	claudeMaxTail  = 1 << 20
	claudeMaxTails = 256
	// claudeStartSlack is the largest gap between the start of the
	// process and "startedAt" of the session file.
	claudeStartSlack = 30_000
	claudeFileMax    = 64 << 10
)

// tail is the cached result of the last transcript read. It holds no
// other text of the records.
type tail struct {
	size  int64
	mtime time.Time
	// end is the offset after the last full line that the read saw.
	end          int64
	title, model string
}

// Claude is the profile of Claude Code. It reads the session file in
// ~/.claude/sessions and the end of the transcript. It never opens the
// ".key" files of the folder.
type Claude struct {
	home fs.FS

	mu    sync.Mutex
	tails map[string]tail
}

// NewClaude returns the profile. home is rooted at the home folder.
func NewClaude(home fs.FS) *Claude {
	return &Claude{home: orNoHome(home), tails: map[string]tail{}}
}

func (c *Claude) Kind() string      { return "claude" }
func (c *Claude) EnvKeys() []string { return nil }

// ArgNames lists the names that need the argv.
func (c *Claude) ArgNames() []string { return []string{"claude", "node", "bun"} }

// Match accepts the claude binary and the node or bun run of its script.
func (c *Claude) Match(p Proc) bool {
	switch normName(p.Name) {
	case "claude":
		return true
	case "node", "bun":
		return argv(p.Args()).endsWith("claude-code/cli.js", "claude-code/bin/claude.exe")
	}
	return false
}

type claudeSessionFile struct {
	PID       int32  `json:"pid"`
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	StartedAt int64  `json:"startedAt"`
	Version   string `json:"version"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
}

// Session reads the session file and the end of the transcript.
func (c *Claude) Session(p Proc, _ Env) Agent {
	a := Agent{Kind: "claude", Headless: argv(p.Args()).has("-p", "--print")}
	f, ok := c.sessionFile(p)
	if !ok {
		return a
	}
	a.SessionID, a.Cwd, a.Version, a.Status = f.SessionID, f.Cwd, f.Version, f.Status
	if f.Kind != "" && f.Kind != "interactive" {
		a.Headless = true
	}
	cwd := f.Cwd
	if cwd == "" {
		cwd = p.Cwd()
	}
	if !validSessionID(f.SessionID) || cwd == "" {
		return a
	}
	a.Ref = path.Join(".claude", "projects", claudeProjectDir(cwd), f.SessionID+".jsonl")
	a.Title, a.Model = c.transcript(a.Ref)
	return a
}

// Detail returns a. Session reads all Claude data on each sample.
func (c *Claude) Detail(_ context.Context, a Agent) Agent { return a }

// sessionFile reads sessions/<pid>.json. It skips a file of another
// process (start time mismatch).
func (c *Claude) sessionFile(p Proc) (claudeSessionFile, bool) {
	var f claudeSessionFile
	file, err := c.home.Open(path.Join(".claude", "sessions", strconv.Itoa(int(p.PID))+".json"))
	if err != nil {
		return f, false
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, claudeFileMax))
	if err != nil || json.Unmarshal(b, &f) != nil {
		return f, false
	}
	if f.PID != p.PID {
		return f, false
	}
	if f.StartedAt > 0 && p.StartMS > 0 && abs64(f.StartedAt-p.StartMS) > claudeStartSlack {
		return f, false
	}
	return f, true
}

// claudeProjectDir returns the folder name of a cwd: each character that
// is not [A-Za-z0-9] becomes "-". Claude counts UTF-16 units, so a
// character outside the BMP gives two dashes.
func claudeProjectDir(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

func validSessionID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// transcript returns the last title and model of a transcript. It reads
// the file only when the size or the mtime changed.
func (c *Claude) transcript(ref string) (title, model string) {
	f, err := c.home.Open(ref)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", ""
	}
	size, mtime := st.Size(), st.ModTime()

	c.mu.Lock()
	t, cached := c.tails[ref]
	c.mu.Unlock()
	if cached && t.size == size && t.mtime.Equal(mtime) {
		return t.title, t.model
	}
	ra, ok := f.(io.ReaderAt)
	if !ok {
		return t.title, t.model
	}
	var from int64
	if cached && size > t.size {
		from = t.end
	} else {
		t = tail{}
	}
	title, model, end, err := lastRecords(ra, size, from)
	if err != nil {
		return t.title, t.model
	}
	if title == "" {
		title = t.title
	}
	if model == "" {
		model = t.model
	}
	c.mu.Lock()
	if len(c.tails) >= claudeMaxTails {
		clear(c.tails)
	}
	c.tails[ref] = tail{size: size, mtime: mtime, end: end, title: title, model: model}
	c.mu.Unlock()
	return title, model
}

type claudeRecord struct {
	Type      string          `json:"type"`
	AITitle   string          `json:"aiTitle"`
	Sidechain bool            `json:"isSidechain"`
	Message   json.RawMessage `json:"message"`
}

// lastRecords reads [from, size) from the end in 64 KiB chunks, at most
// 1 MiB. It returns the last ai-title and the model of the last assistant
// record. end is the offset after the last full line. from must be 0 or
// the end of a line.
func lastRecords(r io.ReaderAt, size, from int64) (title, model string, end int64, err error) {
	lo := max(from, size-claudeMaxTail, 0)
	// The first line of the window is full only when the window starts
	// at a line start.
	firstFull := lo == from
	end = lo
	endSet := false
	var carry []byte
	pos := size

	handle := func(line []byte) {
		wantTitle := title == "" && bytes.Contains(line, []byte(`"ai-title"`))
		wantModel := model == "" && bytes.Contains(line, []byte(`"assistant"`))
		if !wantTitle && !wantModel {
			return
		}
		var rec claudeRecord
		_ = json.Unmarshal(line, &rec)
		switch {
		case wantTitle && rec.Type == "ai-title":
			title = rec.AITitle
		case wantModel && rec.Type == "assistant" && !rec.Sidechain:
			var m struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(rec.Message, &m) == nil && m.Model != "" && m.Model != "<synthetic>" {
				model = m.Model
			}
		}
	}

	for pos > lo && (title == "" || model == "") {
		n := min(int64(claudeChunk), pos-lo)
		buf := make([]byte, int(n)+len(carry))
		got, rerr := r.ReadAt(buf[:n], pos-n)
		if int64(got) < n && rerr != nil {
			return "", "", from, rerr
		}
		copy(buf[n:], carry)
		pos -= n
		stop := len(buf)
		for title == "" || model == "" {
			i := bytes.LastIndexByte(buf[:stop], '\n')
			if i < 0 {
				break
			}
			if !endSet {
				end, endSet = pos+int64(i)+1, true
			}
			handle(buf[i+1 : stop])
			stop = i
		}
		carry = append(carry[:0], buf[:stop]...)
	}
	if pos == lo && firstFull && (title == "" || model == "") {
		handle(carry)
	}
	return title, model, end, nil
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

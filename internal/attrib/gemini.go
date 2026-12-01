package attrib

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
)

const (
	geminiMaxDirs   = 200
	geminiMaxCands  = 8
	geminiScanLines = 200
	geminiFileMax   = 4 << 20
)

var geminiTmp = path.Join(".gemini", "tmp")

// Gemini is the profile of the Gemini CLI. The layout
// .gemini/tmp/<project>/chats/session-*.jsonl was checked on one Mac.
// The <project> folder is the SHA-256 of the cwd, or a name with a
// .project_root file. Detail returns the agent unchanged when the layout differs.
type Gemini struct {
	home fs.FS
}

// NewGemini returns the profile. home is rooted at the home folder.
func NewGemini(home fs.FS) *Gemini { return &Gemini{home: orNoHome(home)} }

func (g *Gemini) Kind() string      { return "gemini" }
func (g *Gemini) EnvKeys() []string { return nil }

// ArgNames lists the names that need the argv.
func (g *Gemini) ArgNames() []string { return []string{"gemini", "node"} }

// Match accepts the gemini binary and the node run of its package.
func (g *Gemini) Match(p Proc) bool {
	switch normName(p.Name) {
	case "gemini":
		return true
	case "node":
		return argv(p.Args()).contains("@google/gemini-cli")
	}
	return false
}

// Session sets the headless flag (-p) and the model from the argv.
func (g *Gemini) Session(p Proc, _ Env) Agent {
	args := argv(p.Args())
	return Agent{
		Kind:     "gemini",
		Model:    args.value("-m", "--model"),
		Headless: args.has("-p", "--prompt"),
	}
}

type geminiRecord struct {
	SessionID string          `json:"sessionId"`
	Type      string          `json:"type"`
	Content   json.RawMessage `json:"content"`
	Messages  []geminiRecord  `json:"messages"`
}

// Detail finds the newest chat file of the project folder that changed
// after the process start. It takes the id and the first prompt from it.
func (g *Gemini) Detail(ctx context.Context, a Agent) Agent {
	if a.StartMS <= 0 || a.Cwd == "" {
		return a
	}
	start := time.UnixMilli(a.StartMS)
	var cands []candidate
	for _, dir := range g.projectDirs(ctx, a.Cwd) {
		chats := path.Join(dir, "chats")
		ents, err := fs.ReadDir(g.home, chats)
		if err != nil {
			continue
		}
		for _, e := range ents {
			name := e.Name()
			if e.IsDir() || !strings.HasPrefix(name, "session-") {
				continue
			}
			if info, err := e.Info(); err == nil && !info.ModTime().Before(start) {
				cands = append(cands, candidate{path.Join(chats, name), info.ModTime()})
			}
		}
	}
	slices.SortFunc(cands, func(x, y candidate) int { return y.mtime.Compare(x.mtime) })
	for _, c := range cands[:min(len(cands), geminiMaxCands)] {
		if id, title, ok := g.read(c.path); ok {
			a.SessionID = id
			if a.Title == "" {
				a.Title = title
			}
			a.Ref = c.path
			return a
		}
	}
	return a
}

// projectDirs returns the folders of the cwd: the SHA-256 name, and each
// folder with a .project_root file that holds the cwd.
func (g *Gemini) projectDirs(ctx context.Context, cwd string) []string {
	sum := sha256.Sum256([]byte(cwd))
	byHash := path.Join(geminiTmp, hex.EncodeToString(sum[:]))
	var out []string
	if st, err := fs.Stat(g.home, byHash); err == nil && st.IsDir() {
		out = append(out, byHash)
	}
	ents, err := fs.ReadDir(g.home, geminiTmp)
	if err != nil {
		return out
	}
	for i, e := range ents {
		if i >= geminiMaxDirs || ctx.Err() != nil {
			break
		}
		dir := path.Join(geminiTmp, e.Name())
		if !e.IsDir() || dir == byHash {
			continue
		}
		root, err := fs.ReadFile(g.home, path.Join(dir, ".project_root"))
		if err == nil && strings.TrimSpace(string(root)) == cwd {
			out = append(out, dir)
		}
	}
	return out
}

// read returns the session id and the first user prompt of a chat file.
// Old versions write one JSON document. New versions write JSON lines.
func (g *Gemini) read(file string) (id, title string, ok bool) {
	f, err := g.home.Open(file)
	if err != nil {
		return "", "", false
	}
	defer f.Close()
	if strings.HasSuffix(file, ".json") {
		var doc geminiRecord
		if json.NewDecoder(io.LimitReader(f, geminiFileMax)).Decode(&doc) != nil {
			return "", "", false
		}
		for _, m := range doc.Messages {
			if m.Type == "user" {
				title = geminiPrompt(m.Content)
				break
			}
		}
		return doc.SessionID, title, doc.SessionID != ""
	}
	sc := bufio.NewScanner(io.LimitReader(f, geminiFileMax))
	sc.Buffer(nil, geminiFileMax)
	for i := 0; i < geminiScanLines && sc.Scan(); i++ {
		line := sc.Bytes()
		var rec geminiRecord
		switch {
		case id == "" && bytes.Contains(line, []byte(`"sessionId"`)):
			_ = json.Unmarshal(line, &rec)
			id = rec.SessionID
		case id != "" && bytes.Contains(line, []byte(`"user"`)):
			_ = json.Unmarshal(line, &rec)
			if rec.Type == "user" {
				return id, geminiPrompt(rec.Content), true
			}
		}
	}
	return id, "", id != ""
}

// geminiPrompt reads the content of a user record: a string, or a list of
// parts with a "text" key.
func geminiPrompt(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return promptTitle(s)
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		for _, p := range parts {
			if t := promptTitle(p.Text); t != "" {
				return t
			}
		}
	}
	return ""
}

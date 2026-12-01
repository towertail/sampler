package attrib

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
)

const (
	codexMaxDays    = 14
	codexMaxCands   = 8
	codexMetaMax    = 1 << 20
	codexScanLines  = 400
	codexScanBuffer = 2 << 20
	codexIDLen      = 36
)

// codexValueFlags are the flags that take a value, for the subcommand search.
var codexValueFlags = []string{
	"-m", "--model", "-c", "--config", "-C", "--cd", "-p", "--profile",
	"-s", "--sandbox", "-a", "--ask-for-approval", "-i", "--image",
}

// Codex is the profile of the Codex CLI. The rollout layout
// (.codex/sessions/YYYY/MM/DD/rollout-*.jsonl) was checked on one Mac
// with Codex 0.172. Other versions may differ. Detail then returns the
// agent unchanged.
type Codex struct {
	home fs.FS
	now  func() time.Time
}

// NewCodex returns the profile. home is rooted at the home folder.
func NewCodex(home fs.FS) *Codex { return &Codex{home: orNoHome(home), now: time.Now} }

func (c *Codex) Kind() string      { return "codex" }
func (c *Codex) EnvKeys() []string { return nil }

// ArgNames lists the names that need the argv.
func (c *Codex) ArgNames() []string { return []string{"codex", "node"} }

// Match accepts the codex binary and the node run of its script. The
// script path is not checked on a real host.
func (c *Codex) Match(p Proc) bool {
	switch normName(p.Name) {
	case "codex":
		return true
	case "node":
		return argv(p.Args()).endsWith("@openai/codex/bin/codex.js")
	}
	return false
}

// Session sets the headless flag and the model from the argv.
func (c *Codex) Session(p Proc, _ Env) Agent {
	args := argv(p.Args())
	a := Agent{Kind: "codex", Model: args.value("-m", "--model")}
	switch args.subcommand(codexValueFlags...) {
	case "exec", "e", "app-server", "mcp-server":
		a.Headless = true
	}
	return a
}

type codexLine struct {
	Type    string `json:"type"`
	Payload struct {
		ID         string `json:"id"`
		Type       string `json:"type"`
		Role       string `json:"role"`
		Cwd        string `json:"cwd"`
		CLIVersion string `json:"cli_version"`
		Model      string `json:"model"`
		Message    string `json:"message"`
		Content    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"payload"`
}

// Detail finds the rollout file of the session and reads the id, the
// version, the model and the first prompt from it.
func (c *Codex) Detail(ctx context.Context, a Agent) Agent {
	if a.StartMS <= 0 {
		return a
	}
	for _, file := range c.candidates(ctx, a) {
		meta, ok := c.meta(file.path)
		if !ok || a.Cwd != "" && meta.Payload.Cwd != "" && meta.Payload.Cwd != a.Cwd {
			continue
		}
		if id := rolloutID(file.path); id != "" {
			a.SessionID = id
		} else if a.SessionID == "" {
			a.SessionID = meta.Payload.ID
		}
		if a.Version == "" {
			a.Version = meta.Payload.CLIVersion
		}
		title, model := c.scan(file.path)
		if a.Title == "" {
			a.Title = title
		}
		if a.Model == "" {
			a.Model = model
		}
		a.Ref = file.path
		return a
	}
	return a
}

type candidate struct {
	path  string
	mtime time.Time
}

// candidates lists the rollout files that changed after the process
// start, newest first.
func (c *Codex) candidates(ctx context.Context, a Agent) []candidate {
	now := c.now()
	start := time.UnixMilli(a.StartMS)
	// The day folder uses local time. Start one day early for a zone gap.
	day := start.In(now.Location())
	d := time.Date(day.Year(), day.Month(), day.Day()-1, 12, 0, 0, 0, now.Location())
	var out []candidate
	for n := 0; n < codexMaxDays && d.Before(now.AddDate(0, 0, 1)); n, d = n+1, d.AddDate(0, 0, 1) {
		if ctx.Err() != nil {
			return nil
		}
		dir := path.Join(".codex", "sessions", d.Format("2006"), d.Format("01"), d.Format("02"))
		ents, err := fs.ReadDir(c.home, dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			name := e.Name()
			if e.IsDir() || !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			info, err := e.Info()
			if err != nil || info.ModTime().Before(start) {
				continue
			}
			out = append(out, candidate{path.Join(dir, name), info.ModTime()})
		}
	}
	slices.SortFunc(out, func(x, y candidate) int { return y.mtime.Compare(x.mtime) })
	return out[:min(len(out), codexMaxCands)]
}

// meta reads the first record of a rollout file (session_meta).
func (c *Codex) meta(file string) (codexLine, bool) {
	var m codexLine
	f, err := c.home.Open(file)
	if err != nil {
		return m, false
	}
	defer f.Close()
	if json.NewDecoder(io.LimitReader(f, codexMetaMax)).Decode(&m) != nil || m.Type != "session_meta" {
		return m, false
	}
	return m, true
}

// scan reads the first user prompt and the model of the first turn.
// It skips the context records that start with "<".
func (c *Codex) scan(file string) (title, model string) {
	f, err := c.home.Open(file)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, codexScanBuffer)
	for i := 0; i < codexScanLines && sc.Scan() && (title == "" || model == ""); i++ {
		line := sc.Bytes()
		wantTitle := title == "" && bytes.Contains(line, []byte(`"user`))
		wantModel := model == "" && bytes.Contains(line, []byte(`"turn_context"`))
		if !wantTitle && !wantModel {
			continue
		}
		var rec codexLine
		_ = json.Unmarshal(line, &rec)
		switch {
		case wantModel && rec.Type == "turn_context":
			model = rec.Payload.Model
		case wantTitle && rec.Type == "event_msg" && rec.Payload.Type == "user_message":
			title = codexPrompt(rec.Payload.Message)
		case wantTitle && rec.Type == "response_item" && rec.Payload.Type == "message" && rec.Payload.Role == "user":
			for _, part := range rec.Payload.Content {
				if title = codexPrompt(part.Text); title != "" {
					break
				}
			}
		}
	}
	return title, model
}

// codexPrompt returns the title of a prompt, or "" for a context record.
func codexPrompt(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "<") {
		return ""
	}
	return promptTitle(s)
}

// rolloutID returns the session id in the name rollout-<time>-<uuid>.jsonl.
func rolloutID(file string) string {
	name := strings.TrimSuffix(path.Base(file), ".jsonl")
	if len(name) < codexIDLen {
		return ""
	}
	id := name[len(name)-codexIDLen:]
	for i, r := range id {
		isDash := i == 8 || i == 13 || i == 18 || i == 23
		if isDash != (r == '-') || !isDash && !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return ""
		}
	}
	return id
}

package attrib

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"path"
	"strings"
)

const (
	opencodeMaxProjects = 100
	opencodeFileMax     = 1 << 20
)

var opencodeSessionDir = path.Join(".local", "share", "opencode", "storage", "session")

// OpenCode is the profile of OpenCode. Detail reads the JSON session
// store (storage/session/<project>/ses_*.json), which was checked on one
// Mac with an old version (1.0.x). Newer versions keep sessions in
// opencode.db (SQLite). Detail then finds no file and returns the agent
// unchanged.
type OpenCode struct {
	home fs.FS
}

// NewOpenCode returns the profile. home is rooted at the home folder.
func NewOpenCode(home fs.FS) *OpenCode { return &OpenCode{home: orNoHome(home)} }

func (o *OpenCode) Kind() string      { return "opencode" }
func (o *OpenCode) EnvKeys() []string { return nil }

// ArgNames lists the names that need the argv.
func (o *OpenCode) ArgNames() []string { return []string{"opencode"} }

// Match accepts the opencode binary.
func (o *OpenCode) Match(p Proc) bool { return normName(p.Name) == "opencode" }

// Session sets the headless flag (run, serve, web) and the model from the argv.
func (o *OpenCode) Session(p Proc, _ Env) Agent {
	args := argv(p.Args())
	a := Agent{Kind: "opencode", Model: args.value("-m", "--model")}
	switch args.subcommand("-m", "--model", "--port", "--hostname", "--agent", "-s", "--session") {
	case "run", "serve", "web":
		a.Headless = true
	}
	return a
}

type opencodeSession struct {
	ID        string `json:"id"`
	Directory string `json:"directory"`
	Title     string `json:"title"`
	Version   string `json:"version"`
}

// Detail finds the newest session file of the folder that changed after
// the process start.
func (o *OpenCode) Detail(ctx context.Context, a Agent) Agent {
	if a.StartMS <= 0 {
		return a
	}
	for _, file := range o.candidates(ctx, a) {
		s, ok := o.read(file)
		if !ok || a.Cwd != "" && s.Directory != "" && s.Directory != a.Cwd {
			continue
		}
		if s.ID != "" {
			a.SessionID = s.ID
		}
		if a.Version == "" {
			a.Version = s.Version
		}
		if a.Title == "" && !opencodePlaceholder(s.Title) {
			a.Title = promptTitle(s.Title)
		}
		a.Ref = file
		return a
	}
	return a
}

func (o *OpenCode) candidates(ctx context.Context, a Agent) []string {
	projects, err := fs.ReadDir(o.home, opencodeSessionDir)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, pd := range projects[:min(len(projects), opencodeMaxProjects)] {
		if pd.IsDir() {
			dirs = append(dirs, path.Join(opencodeSessionDir, pd.Name()))
		}
	}
	return newestSince(ctx, o.home, dirs, a.StartMS, func(name string) bool {
		return strings.HasPrefix(name, "ses_") && strings.HasSuffix(name, ".json")
	})
}

func (o *OpenCode) read(file string) (opencodeSession, bool) {
	var s opencodeSession
	f, err := o.home.Open(file)
	if err != nil {
		return s, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, opencodeFileMax))
	return s, err == nil && json.Unmarshal(b, &s) == nil
}

// opencodePlaceholder tells whether t is the default title that OpenCode
// sets before it makes a real title.
func opencodePlaceholder(t string) bool {
	return t == "" || strings.HasPrefix(t, "New session - ") || strings.HasPrefix(t, "Child session - ")
}

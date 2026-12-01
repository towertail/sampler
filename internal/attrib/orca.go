package attrib

import (
	"context"
	"encoding/json"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const orcaListTTL = 60 * time.Second

// orcaApp is the path of the CLI in the app, for a PATH without orca.
const orcaApp = "/Applications/Orca.app/Contents/Resources/bin/orca"

// Orca is the driver for the Orca app. The names, the env keys and the
// output of `orca terminal list --json` were checked on a Mac with
// Orca 1.4. The terminal host process is named "Orca Agents" and the
// app is named "Orca". The shell of a terminal holds the env keys.
type Orca struct {
	*envDriver
	run Runner
	now func() time.Time

	mu    sync.Mutex
	at    time.Time
	terms map[string]orcaTerminal
}

type orcaTerminal struct {
	Handle       string `json:"handle"`
	Title        string `json:"title"`
	WorktreePath string `json:"worktreePath"`
	Orphaned     bool   `json:"orphaned"`
}

// NewOrca returns the driver (rank 80). run is nil on a host with no
// command access. Detail then keeps the match context.
func NewOrca(run Runner) *Orca {
	ctx := map[string]string{"terminal": "ORCA_TERMINAL_HANDLE", "version": "ORCA_APP_VERSION"}
	derive := func(_ Proc, env Env, c map[string]string) {
		if id := env.Get("ORCA_WORKTREE_ID"); id != "" {
			c["worktree_id"] = shortWorktreeID(id)
		}
	}
	keys := []string{"ORCA_WORKTREE_ID", "TERM_PROGRAM"}
	return &Orca{
		envDriver: newEnvDriver("orca", 80,
			envProfile{kind: "orca", names: []string{"orca", "orca agents", "orca helper*"}, ctx: ctx, derive: derive, keys: keys},
			envProfile{kind: "orca", marker: "ORCA_TERMINAL_HANDLE", ctx: ctx, derive: derive, keys: keys},
		),
		run: run,
		now: time.Now,
	}
}

// shortWorktreeID cuts the folder path of "<repo-id>::<path>" to its
// last element. The path of the user stays on the host.
func shortWorktreeID(id string) string {
	repo, p, ok := strings.Cut(id, "::")
	if !ok {
		return id
	}
	return repo + "::" + path.Base(strings.ReplaceAll(p, `\`, "/"))
}

// Detail adds the tab title and the worktree name. One CLI call serves
// all layers for 60 s. An error keeps the layer as it is.
func (o *Orca) Detail(ctx context.Context, l Layer) Layer {
	h := l.Ctx["terminal"]
	if h == "" || o.run == nil {
		return l
	}
	t, ok := o.terminals(ctx)[h]
	if !ok {
		return l
	}
	out := make(map[string]string, len(l.Ctx)+3)
	for k, v := range l.Ctx {
		out[k] = v
	}
	if t.Title != "" {
		out["tab_title"] = t.Title
	}
	if t.WorktreePath != "" {
		out["workspace"] = path.Base(strings.ReplaceAll(t.WorktreePath, `\`, "/"))
	}
	out["orphaned"] = strconv.FormatBool(t.Orphaned)
	l.Ctx = out
	return l
}

func (o *Orca) terminals(ctx context.Context) map[string]orcaTerminal {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.at.IsZero() && o.now().Sub(o.at) < orcaListTTL {
		return o.terms
	}
	o.at = o.now()
	o.terms = nil
	b, err := o.run.Output(ctx, "orca", "terminal", "list", "--json")
	if err != nil {
		if b, err = o.run.Output(ctx, orcaApp, "terminal", "list", "--json"); err != nil {
			return nil
		}
	}
	var res struct {
		OK     bool `json:"ok"`
		Result struct {
			Terminals []orcaTerminal `json:"terminals"`
		} `json:"result"`
	}
	if json.Unmarshal(b, &res) != nil || !res.OK {
		return nil
	}
	o.terms = make(map[string]orcaTerminal, len(res.Result.Terminals))
	for _, t := range res.Result.Terminals {
		o.terms[t.Handle] = t
	}
	return o.terms
}

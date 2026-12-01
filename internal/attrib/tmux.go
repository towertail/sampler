package attrib

import (
	"context"
	"regexp"
	"strings"
)

// tmuxFormat prints the session name, the window index and the window
// name, split by tabs.
const tmuxFormat = "#{session_name}\t#{window_index}\t#{window_name}"

var tmuxPane = regexp.MustCompile(`^%[0-9]+$`)

// Tmux is the driver for tmux and GNU screen (rank 40). The env keys
// are from the docs of tmux and screen. The display format was not
// checked on a live server.
type Tmux struct {
	*envDriver
	run Runner
}

// NewTmux returns the driver. run is nil on a host with no command access.
func NewTmux(run Runner) *Tmux {
	return &Tmux{
		envDriver: newEnvDriver("tmux", 40,
			envProfile{
				kind: "tmux", marker: "TMUX", names: []string{"tmux", "tmux: server"},
				ctx: map[string]string{"pane": "TMUX_PANE"},
				// TMUX is "socket,server_pid,session_index".
				derive: func(_ Proc, env Env, c map[string]string) {
					if sock, _, _ := strings.Cut(env.Get("TMUX"), ","); sock != "" {
						c["socket"] = sock
					}
				},
			},
			envProfile{
				kind: "screen", marker: "STY", names: []string{"screen"},
				ctx: map[string]string{"session": "STY"},
			},
		),
		run: run,
	}
}

// Detail adds the session and the window of a tmux pane. The command
// has no shell. A screen layer and an error keep the layer as it is.
func (t *Tmux) Detail(ctx context.Context, l Layer) Layer {
	sock, pane := l.Ctx["socket"], l.Ctx["pane"]
	if l.Kind != "tmux" || t.run == nil || !strings.HasPrefix(sock, "/") || !tmuxPane.MatchString(pane) {
		return l
	}
	b, err := t.run.Output(ctx, "tmux", "-S", sock, "display", "-p", "-t", pane, tmuxFormat)
	if err != nil {
		return l
	}
	f := strings.SplitN(strings.TrimRight(string(b), "\r\n"), "\t", 3)
	if len(f) != 3 {
		return l
	}
	out := make(map[string]string, len(l.Ctx)+3)
	for k, v := range l.Ctx {
		out[k] = v
	}
	for i, k := range []string{"session", "window", "window_name"} {
		if f[i] != "" {
			out[k] = f[i]
		}
	}
	l.Ctx = out
	return l
}

package attrib

import (
	"context"
	"slices"
	"testing"
)

const tmuxSock = "/tmp/tmux-501/default"

func TestTmuxDetail(t *testing.T) {
	var argv []string
	run := runnerFunc(func(_ context.Context, name string, args ...string) ([]byte, error) {
		argv = append(append(argv, name), args...)
		return []byte("work\t2\tmy\twin\n"), nil
	})
	in := Layer{Kind: "tmux", Ctx: map[string]string{"socket": tmuxSock, "pane": "%3"}}
	got := NewTmux(run).Detail(context.Background(), in)
	if got.Ctx["session"] != "work" || got.Ctx["window"] != "2" || got.Ctx["window_name"] != "my\twin" {
		t.Errorf("ctx = %v", got.Ctx)
	}
	if want := []string{"tmux", "-S", tmuxSock, "display", "-p", "-t", "%3", tmuxFormat}; !slices.Equal(argv, want) {
		t.Errorf("argv = %q, want %q", argv, want)
	}
	if in.Ctx["session"] != "" {
		t.Error("Detail changed its input")
	}
}

func TestTmuxDetailRejectsBadInput(t *testing.T) {
	run := &chainRunner{}
	tm := NewTmux(run)
	for _, ctx := range []map[string]string{
		{"socket": "relative", "pane": "%1"},
		{"socket": tmuxSock, "pane": "$(id)"},
		{"socket": tmuxSock},
		{"pane": "%1"},
	} {
		tm.Detail(context.Background(), Layer{Kind: "tmux", Ctx: ctx})
	}
	if run.count() != 0 {
		t.Errorf("runner got %d calls", run.count())
	}
}

func TestTmuxDetailError(t *testing.T) {
	in := Layer{Kind: "tmux", Ctx: map[string]string{"socket": tmuxSock, "pane": "%3"}}
	got := NewTmux(&chainRunner{}).Detail(context.Background(), in)
	if len(got.Ctx) != 2 {
		t.Errorf("ctx = %v", got.Ctx)
	}
	got = NewTmux(&chainRunner{out: map[string]string{
		"tmux -S " + tmuxSock + " display -p -t %3 " + tmuxFormat: "garbage",
	}}).Detail(context.Background(), in)
	if len(got.Ctx) != 2 {
		t.Errorf("ctx = %v", got.Ctx)
	}
}

func TestTmuxNeedsEnv(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "tmux"},
		{pid: 110, ppid: 100, name: "zsh", tty: "pts/1"},
		{pid: 900, ppid: 110, name: "claude"},
	}, Sys{})
	if slices.Contains(driverKinds(ds), "tmux") {
		t.Errorf("stack = %v", driverKinds(ds))
	}
}

// runnerFunc adapts a func to Runner.
type runnerFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

func (f runnerFunc) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	return f(ctx, name, args...)
}

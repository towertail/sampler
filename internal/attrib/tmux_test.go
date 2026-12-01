package attrib

import (
	"context"
	"slices"
	"testing"
)

const tmuxSock = "/tmp/tmux-501/default"

func TestTmuxDetail(t *testing.T) {
	cmd := "tmux -S " + tmuxSock + " display -p -t %3 " + tmuxFormat
	run := &chainRunner{out: map[string]string{cmd: "work\t2\tmy\twin\n"}}
	in := Layer{Kind: "tmux", Ctx: map[string]string{"socket": tmuxSock, "pane": "%3"}}
	got := NewTmux(run).Detail(context.Background(), in)
	if got.Ctx["session"] != "work" || got.Ctx["window"] != "2" || got.Ctx["window_name"] != "my\twin" {
		t.Errorf("ctx = %v", got.Ctx)
	}
	if len(run.calls) != 1 || run.calls[0] != cmd {
		t.Errorf("calls = %q", run.calls)
	}
	if in.Ctx["session"] != "" {
		t.Error("Detail changed its input")
	}
}

func TestTmuxDetailArgs(t *testing.T) {
	var name string
	var args []string
	run := runnerFunc(func(_ context.Context, n string, a ...string) ([]byte, error) {
		name, args = n, a
		return []byte("s\t1\tw\n"), nil
	})
	NewTmux(run).Detail(context.Background(), Layer{Kind: "tmux", Ctx: map[string]string{"socket": tmuxSock, "pane": "%3"}})
	want := []string{"-S", tmuxSock, "display", "-p", "-t", "%3", tmuxFormat}
	if name != "tmux" || !slices.Equal(args, want) {
		t.Errorf("run %s %q, want args %q", name, args, want)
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

func TestScreenMatch(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "SCREEN"},
		{pid: 110, ppid: 100, name: "bash", tty: "pts/1"},
		{pid: 900, ppid: 110, name: "claude", env: Env{"STY": "1234.pts-0.host"}},
	}, Sys{})
	d := driverOf(ds, "screen")
	if d.PID != 100 || d.Ctx["session"] != "1234.pts-0.host" || driverOf(ds, "tmux").Kind != "" {
		t.Errorf("drivers = %+v", ds)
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

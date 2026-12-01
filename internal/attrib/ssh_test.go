package attrib

import (
	"slices"
	"testing"

	"github.com/towertail/sampler/internal/proctree"
)

func TestSSHContext(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "sshd-session"},
		{pid: 110, ppid: 100, name: "zsh", tty: "pts/0"},
		{pid: 900, ppid: 110, name: "claude", env: Env{"SSH_CONNECTION": "100.101.4.22 52144 10.0.0.2 22", "SSH_TTY": "/dev/pts/0"}},
	}, Sys{})
	d := driverOf(ds, "ssh")
	want := map[string]string{"client_ip": "100.101.4.22", "client_port": "52144", "tty": "/dev/pts/0", "user": "u501"}
	for k, v := range want {
		if d.Ctx[k] != v {
			t.Errorf("ctx[%s] = %q, want %q", k, d.Ctx[k], v)
		}
	}
	if d.PID != 100 || d.StartTS != proctree.FormatStart(ent(100, 1, "").StartMS) {
		t.Errorf("driver = %+v, want the start of sshd-session", d)
	}
}

func TestSSHNeedsEnv(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "sshd-session"},
		{pid: 110, ppid: 100, name: "zsh", tty: "pts/0"},
		{pid: 900, ppid: 110, name: "claude"},
	}, Sys{})
	if slices.Contains(driverKinds(ds), "ssh") {
		t.Errorf("stack = %v, want no ssh", driverKinds(ds))
	}
}

func TestSSHNeedsSshdAncestor(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "tmux"},
		{pid: 110, ppid: 100, name: "zsh", tty: "pts/0"},
		{pid: 900, ppid: 110, name: "claude", env: Env{"SSH_CONNECTION": "1.2.3.4 5 6.7.8.9 22"}},
	}, Sys{})
	if slices.Contains(driverKinds(ds), "ssh") {
		t.Errorf("stack = %v, want no ssh from a stale env", driverKinds(ds))
	}
}

func TestSSHTmuxStack(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "sshd-session"},
		{pid: 110, ppid: 100, name: "zsh", tty: "pts/0"},
		{pid: 120, ppid: 110, name: "tmux"},
		{pid: 130, ppid: 120, name: "zsh", tty: "pts/1"},
		{pid: 900, ppid: 130, name: "claude", env: Env{
			"SSH_CONNECTION": "100.101.4.22 52144 10.0.0.2 22", "TMUX": "/tmp/tmux-501/default,120,0", "TMUX_PANE": "%1",
		}},
	}, Sys{})
	if !slices.Equal(driverKinds(ds), []string{"ssh", "tmux", "shell"}) || primaryOf(ds) != "ssh" {
		t.Errorf("stack = %v, primary = %s", driverKinds(ds), primaryOf(ds))
	}
}

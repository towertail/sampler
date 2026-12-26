package attrib

import (
	"slices"
	"testing"
)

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

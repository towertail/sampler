package attrib

import (
	"slices"
	"testing"
)

func TestShellNeedsTTY(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "zsh"},
		{pid: 900, ppid: 100, name: "claude"},
	}, Sys{})
	if !slices.Equal(driverKinds(ds), []string{"detached"}) {
		t.Errorf("stack = %v, want detached", driverKinds(ds))
	}
}

func TestTerminalRanksUnderShell(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "ghostty"},
		{pid: 110, ppid: 100, name: "zsh", tty: "ttys001"},
		{pid: 900, ppid: 110, name: "claude", env: Env{"TERM_PROGRAM": "ghostty"}},
	}, Sys{})
	if !slices.Equal(driverKinds(ds), []string{"terminal", "shell"}) || primaryOf(ds) != "shell" {
		t.Errorf("stack = %v, primary = %s", driverKinds(ds), primaryOf(ds))
	}
}

func TestTerminalAppByEnv(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "weird-term"},
		{pid: 110, ppid: 100, name: "zsh", tty: "ttys001"},
		{pid: 900, ppid: 110, name: "claude", env: Env{"TERM_PROGRAM": "WeirdTerm", "TERM_PROGRAM_VERSION": "2"}},
	}, Sys{})
	d := driverOf(ds, "terminal")
	if d.PID != 100 || d.Ctx["app"] != "WeirdTerm" || d.Ctx["version"] != "2" {
		t.Errorf("drivers = %+v", ds)
	}
}

func TestTerminalSkipsOwnedValues(t *testing.T) {
	for _, v := range []string{"vscode", "Orca", "tmux"} {
		ds := chainDrivers(t, []tp{
			{pid: 100, ppid: 1, name: "weird-term"},
			{pid: 110, ppid: 100, name: "zsh", tty: "ttys001"},
			{pid: 900, ppid: 110, name: "claude", env: Env{"TERM_PROGRAM": v}},
		}, Sys{})
		if slices.Contains(driverKinds(ds), "terminal") {
			t.Errorf("TERM_PROGRAM=%s: stack = %v", v, driverKinds(ds))
		}
	}
}

func TestShellNeedsNoTTYOnWindows(t *testing.T) {
	shellGOOS = "windows"
	t.Cleanup(func() { shellGOOS = "linux" })
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "pwsh"},
		{pid: 900, ppid: 100, name: "claude"},
	}, Sys{})
	if !slices.Equal(driverKinds(ds), []string{"shell"}) {
		t.Errorf("stack = %v, want shell", driverKinds(ds))
	}
}

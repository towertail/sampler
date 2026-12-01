package attrib

import (
	"slices"
	"testing"
)

func TestSchedulerCron(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "cron"},
		{pid: 110, ppid: 100, name: "sh"},
		{pid: 900, ppid: 110, name: "claude"},
	}, Sys{})
	if !slices.Equal(driverKinds(ds), []string{"cron"}) || ds[0].PID != 100 {
		t.Errorf("drivers = %+v", ds)
	}
}

func TestSchedulerLaunchd(t *testing.T) {
	run := func(label string) []string {
		return driverKinds(chainDrivers(t, []tp{
			{pid: 100, ppid: 1, name: "sh"},
			{pid: 900, ppid: 100, name: "claude", env: Env{"XPC_SERVICE_NAME": label}},
		}, Sys{}))
	}
	if got := run("com.example.nightly"); !slices.Equal(got, []string{"launchd"}) {
		t.Errorf("label: stack = %v", got)
	}
	for _, label := range []string{"0", "application.com.apple.Terminal.1.2", ""} {
		if got := run(label); !slices.Equal(got, []string{"detached"}) {
			t.Errorf("label %q: stack = %v, want detached", label, got)
		}
	}
}

func TestSchedulerLaunchdOutranksShell(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "zsh", tty: "ttys001"},
		{pid: 900, ppid: 100, name: "claude", env: Env{"XPC_SERVICE_NAME": "com.example.nightly"}},
	}, Sys{})
	if primaryOf(ds) != "launchd" {
		t.Errorf("drivers = %+v", ds)
	}
}

func TestDriverEnvIsAsTheAgentHasIt(t *testing.T) {
	// The ancestor is a launchd job, but the agent has the login label "0".
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "sh", env: Env{"XPC_SERVICE_NAME": "com.example.app"}},
		{pid: 900, ppid: 100, name: "claude", env: Env{"XPC_SERVICE_NAME": "0"}},
	}, Sys{})
	if !slices.Equal(driverKinds(ds), []string{"detached"}) {
		t.Errorf("stack = %v, want detached", driverKinds(ds))
	}
	// An ancestor fills a key that the agent env lacks.
	ds = chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "sh", env: Env{"XPC_SERVICE_NAME": "com.example.app"}},
		{pid: 900, ppid: 100, name: "claude"},
	}, Sys{})
	if !slices.Equal(driverKinds(ds), []string{"launchd"}) {
		t.Errorf("stack = %v, want launchd", driverKinds(ds))
	}
}

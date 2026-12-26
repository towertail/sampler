package attrib

import (
	"slices"
	"testing"
)

var githubEnv = Env{
	"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "acme/app", "GITHUB_RUN_ID": "4242",
	"GITHUB_SERVER_URL": "https://github.com", "CI": "true",
}

func TestEnvProfileGitHubNoRunnerName(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 120, ppid: 1, name: "bash"},
		{pid: 130, ppid: 120, name: "sh"},
		{pid: 900, ppid: 130, name: "claude", env: githubEnv},
	}, Sys{})
	if len(ds) != 1 || ds[0].Kind != "github" || ds[0].PID != 120 {
		t.Errorf("drivers = %+v, want github on the outermost ancestor", ds)
	}
}

func TestEnvProfileGenericCILast(t *testing.T) {
	chain := func(env Env) []tp {
		return []tp{
			{pid: 100, ppid: 1, name: "gitlab-runner"},
			{pid: 110, ppid: 100, name: "sh"},
			{pid: 900, ppid: 110, name: "claude", env: env},
		}
	}
	ds := chainDrivers(t, chain(Env{"CI": "true", "GITLAB_CI": "true"}), Sys{})
	if !slices.Equal(driverKinds(ds), []string{"gitlab"}) {
		t.Errorf("stack = %v, want only gitlab", driverKinds(ds))
	}
	ds = chainDrivers(t, chain(Env{"CI": "true"}), Sys{})
	if !slices.Equal(driverKinds(ds), []string{"ci"}) {
		t.Errorf("stack = %v, want ci", driverKinds(ds))
	}
}

func TestEnvProfileMarkerValue(t *testing.T) {
	for _, v := range []string{"", "0", "false", "FALSE"} {
		ds := chainDrivers(t, []tp{
			{pid: 100, ppid: 1, name: "sh"},
			{pid: 900, ppid: 100, name: "claude", env: Env{"CI": v}},
		}, Sys{})
		if !slices.Equal(driverKinds(ds), []string{"detached"}) {
			t.Errorf("CI=%q: stack = %v, want detached", v, driverKinds(ds))
		}
	}
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "sh"},
		{pid: 900, ppid: 100, name: "claude", env: Env{"GITHUB_ACTIONS": "yes"}},
	}, Sys{})
	if !slices.Equal(driverKinds(ds), []string{"detached"}) {
		t.Errorf("GITHUB_ACTIONS=yes: stack = %v, want detached", driverKinds(ds))
	}
}

func TestEnvProfileNamePatterns(t *testing.T) {
	r := envProfile{names: []string{"exact", "pre*", "*mid*"}}
	for name, want := range map[string]bool{
		"exact": true, "Exact.exe": true, "exact2": false, "prefix": true, "xpre": false,
		"a-mid-b": true, "mid": true, "mi": false, "": false,
	} {
		if got := r.nameMatches(name); got != want {
			t.Errorf("nameMatches(%q) = %v, want %v", name, got, want)
		}
	}
}

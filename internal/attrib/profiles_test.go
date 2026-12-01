package attrib

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestDefaultProfilesOrder(t *testing.T) {
	agents, _ := DefaultProfiles(Sys{Home: fstest.MapFS{}})
	var got []string
	for _, a := range agents {
		got = append(got, a.Kind())
	}
	want := []string{"claude", "codex", "opencode", "gemini", "generic"}
	if len(got) != len(want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("kinds = %v, want %v", got, want)
		}
	}
}

func TestProfilesNeedNoEnv(t *testing.T) {
	agents, _ := DefaultProfiles(Sys{})
	for _, a := range agents {
		if keys := a.EnvKeys(); len(keys) != 0 {
			t.Errorf("%s reads env keys %v", a.Kind(), keys)
		}
	}
}

func TestProfilesNilHome(t *testing.T) {
	agents, _ := DefaultProfiles(Sys{})
	for _, a := range agents {
		p := testProc(5, 1000, a.Kind(), "/x", a.Kind())
		s := a.Session(p, nil)
		s.StartMS, s.Cwd = 1000, "/x"
		if got := a.Detail(context.Background(), s); got != s {
			t.Errorf("%s: Detail changed the agent with no home", a.Kind())
		}
	}
}

// The profiles read the home folder through fs.FS only.
var _ fs.FS = noHome{}

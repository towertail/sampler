package attrib

import "testing"

func TestGenericMatchExe(t *testing.T) {
	g := NewGeneric(nil)
	cases := map[string]string{
		"aider.exe": "aider", "aider": "aider", "cursor-agent": "cursor-agent",
		"amp": "amp", "goose.exe": "goose", "AIDER.EXE": "aider",
	}
	for name, kind := range cases {
		p := testProc(1, 1, name, "")
		if !g.Match(p) {
			t.Errorf("Match(%s) = false", name)
			continue
		}
		if a := g.Session(p, nil); a.Kind != kind {
			t.Errorf("Session(%s).Kind = %q, want %q", name, a.Kind, kind)
		}
	}
	for _, name := range []string{"ampere", "aider-helper", "zsh"} {
		if g.Match(testProc(1, 1, name, "")) {
			t.Errorf("Match(%s) = true", name)
		}
	}
}

func TestGenericHeadless(t *testing.T) {
	g := NewGeneric(nil)
	if a := g.Session(testProc(1, 1, "goose", "", "goose", "run", "-t", "x"), nil); !a.Headless {
		t.Error("goose run is not headless")
	}
	if a := g.Session(testProc(1, 1, "goose", "", "goose", "session"), nil); a.Headless {
		t.Error("goose session is headless")
	}
}

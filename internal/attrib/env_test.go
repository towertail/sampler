package attrib

import (
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"testing"
	"time"
)

func TestParseEnvKeepsOnlyAllowedKeys(t *testing.T) {
	raw := []byte("CLAUDE_CODE_OAUTH_TOKEN=x\x00TMUX=y\x00GITHUB_TOKEN=z\x00NOEQUALS\x00")
	got := parseEnv(raw, []string{"TMUX"})
	if len(got) != 1 || got["TMUX"] != "y" {
		t.Errorf("parseEnv = %v, want only TMUX=y", got)
	}
}

func TestParseEnvValueWithEquals(t *testing.T) {
	got := parseEnv([]byte("A=b=c\x00B="), []string{"A", "B"})
	if got["A"] != "b=c" || got["B"] != "" || len(got) != 2 {
		t.Errorf("parseEnv = %v", got)
	}
}

func TestProcEnvNoKeysReadsNothing(t *testing.T) {
	r := &ProcEnv{raw: func(int32) ([]byte, error) {
		t.Error("raw read with no keys")
		return nil, nil
	}}
	if got := r.Read(1, nil); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestEnvOnly(t *testing.T) {
	e := Env{"A": "1", "B": "2"}
	if got := e.only([]string{"A"}); len(got) != 1 || got["A"] != "1" {
		t.Errorf("only = %v", got)
	}
	if got := e.only(nil); got != nil {
		t.Errorf("only(nil) = %v", got)
	}
	if e.Get("B") != "2" || e.Get("C") != "" || Env(nil).Get("A") != "" {
		t.Error("Get")
	}
}

// TestHelperSleep is the child of TestProcEnvReadsOwnProcess.
func TestHelperSleep(t *testing.T) {
	if os.Getenv("TT_HELPER") != "1" {
		t.Skip("helper process")
	}
	time.Sleep(30 * time.Second)
}

func TestProcEnvReadsOwnProcess(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("linux and darwin only")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperSleep$")
	cmd.Env = append(os.Environ(), "TT_HELPER=1", "TT_A=1", "TT_SECRET=2")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	var got Env
	for i := 0; i < 50; i++ {
		got = NewProcEnv().Read(int32(cmd.Process.Pid), []string{"TT_A"})
		if len(got) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(got) != 1 || got["TT_A"] != "1" {
		t.Errorf("Read = %v, want only TT_A=1", got)
	}
}

func TestAllowListHasNoSecrets(t *testing.T) {
	bad := regexp.MustCompile(`(?i)token|secret|key|pass|auth|cookie|credential`)
	agents, drivers := DefaultProfiles(Sys{})
	for _, a := range agents {
		for _, k := range a.EnvKeys() {
			if bad.MatchString(k) {
				t.Errorf("agent %s has the key %q", a.Kind(), k)
			}
		}
	}
	for _, d := range drivers {
		for _, k := range d.EnvKeys() {
			if bad.MatchString(k) {
				t.Errorf("driver %s has the key %q", d.Kind(), k)
			}
		}
	}
}

//go:build !windows

package attrib

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestExecRunnerTimeout(t *testing.T) {
	r := ExecRunner{Timeout: 100 * time.Millisecond}
	start := time.Now()
	_, err := r.Output(context.Background(), "sleep", "5")
	if err == nil {
		t.Error("no error")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v, want less than 1s", d)
	}
}

func TestExecRunnerNoShell(t *testing.T) {
	out, err := ExecRunner{}.Output(context.Background(), "echo", "$HOME")
	if err != nil || strings.TrimSpace(string(out)) != "$HOME" {
		t.Errorf("out = %q, err = %v", out, err)
	}
}

func TestExecRunnerEnv(t *testing.T) {
	t.Setenv("TT_SECRET", "x")
	t.Setenv("HOME", "/tmp/tt-home")
	out, err := ExecRunner{}.Output(context.Background(), "env")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		k, _, _ := strings.Cut(line, "=")
		if k != "PATH" && k != "HOME" && k != "__CF_USER_TEXT_ENCODING" {
			t.Errorf("the child sees %q", line)
		}
	}
	if !strings.Contains(string(out), "HOME=/tmp/tt-home") {
		t.Errorf("env = %q", out)
	}
}

func TestExecRunnerMaxOut(t *testing.T) {
	_, err := ExecRunner{MaxOut: 10}.Output(context.Background(), "echo", "this line is longer than ten bytes")
	if err != errOutputTooLarge {
		t.Errorf("err = %v, want errOutputTooLarge", err)
	}
}

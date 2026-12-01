package attrib

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

const (
	defaultRunTimeout = 2 * time.Second
	defaultRunMaxOut  = 1 << 20
)

var errOutputTooLarge = errors.New("command output is too large")

// Runner runs a command and returns its output.
type Runner interface {
	Output(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecRunner runs a command with no shell and a minimal environment.
type ExecRunner struct {
	// Timeout is the longest run. Default 2 s.
	Timeout time.Duration
	// MaxOut is the largest output in bytes. Default 1 MiB.
	MaxOut int
}

// Output runs name with args. The child gets only PATH and HOME and has
// no stdin.
func (r ExecRunner) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	timeout, maxOut := r.Timeout, r.MaxOut
	if timeout <= 0 {
		timeout = defaultRunTimeout
	}
	if maxOut <= 0 {
		maxOut = defaultRunMaxOut
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	out := &capBuffer{max: maxOut}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if home := os.Getenv("HOME"); home != "" {
		cmd.Env = append(cmd.Env, "HOME="+home)
	}
	cmd.Stdout = out
	cmd.WaitDelay = 200 * time.Millisecond
	err := cmd.Run()
	if out.over {
		return nil, errOutputTooLarge
	}
	if err != nil {
		return nil, err
	}
	return out.buf.Bytes(), nil
}

// capBuffer is a buffer that fails when it holds more than max bytes.
type capBuffer struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (b *capBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.max {
		b.over = true
		return 0, errOutputTooLarge
	}
	return b.buf.Write(p)
}

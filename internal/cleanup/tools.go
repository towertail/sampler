package cleanup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// ErrNoTool means that the action is not a tool action or that the tool
// is not installed.
var ErrNoTool = errors.New("no tool for the action")

// ToolRunner runs a tool action with typed params.
type ToolRunner interface {
	Run(ctx context.Context, action string, params map[string]int64) (string, error)
}

const (
	toolTimeout = 10 * time.Minute
	toolOutput  = 64 << 10
)

// dockerPaths are the only Docker binaries that cleanup runs. There is
// no PATH lookup.
var dockerPaths = []string{"/usr/local/bin/docker", "/opt/homebrew/bin/docker", "/usr/bin/docker"}

// execTools runs fixed argv lists. It never runs a shell.
type execTools struct {
	paths   []string
	timeout time.Duration
	// exec runs bin with args and gives the output. Tests replace it.
	exec func(ctx context.Context, bin string, args []string) (string, error)
}

// NewExecTools returns the tool runner of the host.
func NewExecTools() ToolRunner {
	return &execTools{paths: dockerPaths, timeout: toolTimeout, exec: runCapped}
}

// argv gives the fixed arguments of a tool action. The only input is a
// typed integer.
func argv(action string, params map[string]int64) ([]string, error) {
	until := func() (string, error) {
		h, ok := params[schema.ParamUntilHours]
		if !ok {
			h = schema.KnownActions[action].Defaults[schema.ParamUntilHours]
		}
		if h < 1 || h > maxUntilHours {
			return "", fmt.Errorf("until_hours %d is out of range", h)
		}
		return "until=" + strconv.FormatInt(h, 10) + "h", nil
	}
	switch action {
	case schema.ActionDockerPruneImages:
		f, err := until()
		if err != nil {
			return nil, err
		}
		return []string{"image", "prune", "-a", "-f", "--filter", f}, nil
	case schema.ActionDockerBuilderPrune:
		f, err := until()
		if err != nil {
			return nil, err
		}
		return []string{"builder", "prune", "-f", "--filter", f}, nil
	}
	return nil, ErrNoTool
}

func (t *execTools) Run(ctx context.Context, action string, params map[string]int64) (string, error) {
	args, err := argv(action, params)
	if err != nil {
		return "", err
	}
	bin := ""
	for _, p := range t.paths {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			bin = p
			break
		}
	}
	if bin == "" {
		return "", fmt.Errorf("%w: docker is not in %v", ErrNoTool, t.paths)
	}
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	return t.exec(ctx, bin, args)
}

// cappedBuffer keeps the first toolOutput bytes.
type cappedBuffer struct{ bytes.Buffer }

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := toolOutput - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// runCapped runs bin directly (no shell) and keeps 64 KiB of output.
func runCapped(ctx context.Context, bin string, args []string) (string, error) {
	var out cappedBuffer
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = 10 * time.Second
	err := cmd.Run()
	return out.String(), err
}

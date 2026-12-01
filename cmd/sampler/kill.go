package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

const maxKillGrace = 60

// newStopper returns the stopper of runKill. Tests replace it.
var newStopper = func() interface {
	Stop(ctx context.Context, r proctree.StopRequest) (proctree.StopResult, error)
} {
	return proctree.NewStopper()
}

// runKill stops --pid, and with --tree its children, and writes one
// KillResult line. The exit code is 0 when the stop ran, 1 when the
// process is gone, has a new start time or is protected, and 2 for a bad
// flag. An error line has error set.
func runKill(ctx context.Context, c *cli.Command, stdout io.Writer) error {
	res := schema.KillResult{PID: int32(c.Int("pid")), StartTS: c.String("start")}
	fail := func(code int, err error) error {
		res.Error = err.Error()
		if werr := writeJSON(stdout, res); werr != nil {
			return werr
		}
		return &exitError{code: code, msg: "kill: " + err.Error()}
	}
	if res.PID <= 0 {
		return fail(2, errors.New("--pid must be set and above 0"))
	}
	startMS, err := proctree.ParseStart(res.StartTS)
	if err != nil {
		return fail(2, fmt.Errorf("--start must be a start_ts like 2026-04-20T19:01:12.000Z: %w", err))
	}
	grace := c.Int("grace")
	if grace < 0 || grace > maxKillGrace {
		return fail(2, fmt.Errorf("--grace must be from 0 to %d", maxKillGrace))
	}

	// A closed SSH session must not end the stop between the two signals.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)

	out, err := newStopper().Stop(ctx, proctree.StopRequest{
		PID: res.PID, StartMS: startMS, Tree: c.Bool("tree"), Grace: time.Duration(grace) * time.Second,
	})
	res.Termed, res.Killed, res.Gone = out.Termed, out.Killed, out.Gone
	if err != nil {
		return fail(1, err)
	}
	return writeJSON(stdout, res)
}

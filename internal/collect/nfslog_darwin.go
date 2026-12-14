//go:build darwin

package collect

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"time"
)

const (
	nfsLogBin       = "/usr/bin/log"
	nfsLogPredicate = `sender == "nfs"`
	nfsLogGap       = time.Minute
	// nfsLogMaxStarts is the most starts of the child in nfsLogSpan.
	nfsLogMaxStarts = 6
	nfsLogSpan      = time.Hour
	// nfsLogStartLayout is the time format of `log show --start`.
	nfsLogStartLayout = "2006-01-02 15:04:05-0700"
)

// NFSLog runs `log stream` for the NFS kernel log and sends each line to a sink.
type NFSLog struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func nfsLogStreamCmd(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(ctx, nfsLogBin, "stream", "--style", "ndjson", "--predicate", nfsLogPredicate)
}

// StartNFSLog starts the child. It gives the start error of the first run.
// A child that exits starts again after 1 min, at most 6 starts in 1 h.
func StartNFSLog(ctx context.Context, sink NFSLogSink) (*NFSLog, error) {
	return startNFSLog(ctx, sink, nfsLogStreamCmd, nfsLogGap)
}

func startNFSLog(ctx context.Context, sink NFSLogSink, mk func(context.Context) *exec.Cmd, gap time.Duration) (*NFSLog, error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd, out, err := startNFSCmd(ctx, mk)
	if err != nil {
		cancel()
		return nil, err
	}
	sink.SetLogRunning(true)
	l := &NFSLog{cancel: cancel, done: make(chan struct{})}
	go l.run(ctx, sink, mk, gap, cmd, out)
	return l, nil
}

func startNFSCmd(ctx context.Context, mk func(context.Context) *exec.Cmd) (*exec.Cmd, io.Reader, error) {
	cmd := mk(ctx)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return cmd, out, nil
}

func (l *NFSLog) run(ctx context.Context, sink NFSLogSink, mk func(context.Context) *exec.Cmd, gap time.Duration, cmd *exec.Cmd, out io.Reader) {
	defer close(l.done)
	starts := []time.Time{time.Now()}
	for {
		if cmd != nil {
			_ = readLines(out, sink.ObserveLog)
			_ = cmd.Wait()
			sink.SetLogRunning(false)
		}
		if !sleepCtx(ctx, gap) {
			return
		}
		starts = recentStarts(starts)
		if len(starts) >= nfsLogMaxStarts {
			if !sleepCtx(ctx, time.Until(starts[0].Add(nfsLogSpan))) {
				return
			}
			starts = recentStarts(starts)
		}
		var err error
		cmd, out, err = startNFSCmd(ctx, mk)
		starts = append(starts, time.Now())
		if err != nil {
			cmd = nil
			continue
		}
		sink.SetLogRunning(true)
	}
}

func recentStarts(starts []time.Time) []time.Time {
	i := 0
	for i < len(starts) && time.Since(starts[i]) >= nfsLogSpan {
		i++
	}
	return starts[i:]
}

// sleepCtx waits for d. It gives false when ctx ends first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(max(d, 0))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return ctx.Err() == nil
	}
}

// readLines calls fn for each line of r.
func readLines(r io.Reader, fn func([]byte)) error {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			fn(line)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// Stop ends the child and waits for the reader.
func (l *NFSLog) Stop() {
	if l == nil || l.cancel == nil {
		return
	}
	l.cancel()
	if l.done != nil {
		<-l.done
	}
}

// ReadNFSLog runs `log show` one time for the lines since since, and sends
// them to the sink. It gives the time of the last line.
func ReadNFSLog(ctx context.Context, since time.Time, sink NFSLogSink) (time.Time, error) {
	cmd := exec.CommandContext(ctx, nfsLogBin, "show", "--style", "ndjson",
		"--predicate", nfsLogPredicate, "--start", since.Format(nfsLogStartLayout))
	return readNFSLog(ctx, cmd, sink)
}

func readNFSLog(ctx context.Context, cmd *exec.Cmd, sink NFSLogSink) (time.Time, error) {
	out, err := cmd.StdoutPipe()
	if err != nil {
		return time.Time{}, err
	}
	if err := cmd.Start(); err != nil {
		return time.Time{}, err
	}
	var last time.Time
	_ = readLines(out, func(line []byte) {
		if ts, _, ok := parseLogLine(line); ok && ts.After(last) {
			last = ts
		}
		sink.ObserveLog(line)
	})
	err = cmd.Wait()
	if ctx.Err() != nil {
		return last, ctx.Err()
	}
	return last, err
}

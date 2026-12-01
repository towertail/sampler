//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

// startBashTree starts bash with one sleep child, as a child of the test
// process. It waits until the child runs.
func startBashTree(t *testing.T) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("bash", "-c", "sleep 60 & wait")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start bash: %v", err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		// End the children first, so that no sleep stays behind.
		if tbl, err := proctree.Read(); err == nil {
			for _, e := range tbl.Subtree(int32(cmd.Process.Pid)) {
				_ = syscall.Kill(int(e.PID), syscall.SIGKILL)
			}
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if tbl, err := proctree.Read(); err == nil && len(tbl.Subtree(int32(cmd.Process.Pid))) == 2 {
			return cmd, done
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the child did not start")
	return nil, nil
}

func TestRunKill(t *testing.T) {
	cmd, done := startBashTree(t)
	pid := cmd.Process.Pid
	tbl, _ := proctree.Read()
	kid := tbl.Children(int32(pid))[0]

	var out, errb bytes.Buffer
	code := run([]string{"kill", "--pid", strconv.Itoa(pid), "--start", startOf(t, pid), "--tree", "--grace", "1"}, &out, &errb)
	if code != 0 {
		t.Fatalf("exit = %d, stdout = %s, stderr = %s", code, out.String(), errb.String())
	}
	var res schema.KillResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.PID != int32(pid) || res.Error != "" || !slices.Contains(res.Termed, int32(pid)) || !slices.Contains(res.Termed, kid) {
		t.Errorf("result = %+v, want both pids in termed", res)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("bash still runs")
	}
}

func TestRunKillReused(t *testing.T) {
	cmd, _ := startBashTree(t)
	pid := cmd.Process.Pid
	var out, errb bytes.Buffer
	code := run([]string{"kill", "--pid", strconv.Itoa(pid), "--start", "2001-01-01T00:00:00.000Z", "--tree"}, &out, &errb)
	if code != 1 {
		t.Fatalf("exit = %d", code)
	}
	var res schema.KillResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || res.Error == "" {
		t.Fatalf("stdout = %q", out.String())
	}
	if len(res.Termed)+len(res.Killed) != 0 {
		t.Errorf("result = %+v, want no signal", res)
	}
	if tbl, _ := proctree.Read(); len(tbl.Subtree(int32(pid))) != 2 {
		t.Error("the tree ended")
	}
}

func TestRunKillBadFlag(t *testing.T) {
	for _, args := range [][]string{
		{"kill", "--pid", "5"},
		{"kill", "--start", "2001-01-01T00:00:00.000Z"},
		{"kill", "--pid", "5", "--start", "2001-01-01T00:00:00.000Z", "--grace", "61"},
		{"kill", "--pid", "5", "--start", "2001-01-01T00:00:00.000Z", "--grace", "-1"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v: exit = %d, want 2", args, code)
		}
		var res schema.KillResult
		if err := json.Unmarshal(out.Bytes(), &res); err != nil || res.Error == "" || res.Termed == nil {
			t.Errorf("%v: stdout = %q", args, out.String())
		}
	}
}

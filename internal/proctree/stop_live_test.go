//go:build !windows

package proctree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// startTree starts bash with two sleep children. It waits until the
// children run. The test ends the tree on cleanup.
func startTree(t *testing.T, script string, args ...string) (*exec.Cmd, Entry, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{"-c", script}, args...)...)
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start bash: %v", err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		// End the children first, so that no sleep stays behind.
		if tbl, err := Read(); err == nil {
			for _, e := range tbl.Subtree(int32(cmd.Process.Pid)) {
				_ = syscall.Kill(int(e.PID), syscall.SIGKILL)
			}
		}
	})

	pid := int32(cmd.Process.Pid)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tbl, err := Read()
		if err != nil {
			t.Fatal(err)
		}
		if root, ok := tbl.Get(pid); ok && len(tbl.Subtree(pid)) == 3 {
			return cmd, root, done
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the children did not start")
	return nil, Entry{}, nil
}

func TestStopLive(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "termed")
	_, root, done := startTree(t, `trap 'echo t > "$0"; exit 0' TERM; sleep 60 & sleep 60 & wait`, mark)
	tbl, _ := Read()
	kids := tbl.Children(root.PID)

	res, err := NewStopper().Stop(context.Background(), StopRequest{PID: root.PID, StartMS: root.StartMS, Tree: true, Grace: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the parent still runs")
	}
	if len(res.Termed) != 3 || len(res.Killed) != 0 {
		t.Errorf("res = %+v, want 3 termed and none killed", res)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Errorf("the parent got no SIGTERM: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	after, _ := Read()
	for _, k := range kids {
		if cur, ok := after.Get(k); ok && cur.StartMS == tbl.byPID[k].StartMS {
			t.Errorf("child %d still runs", k)
		}
	}
}

func TestStopLiveKillsStubborn(t *testing.T) {
	_, root, done := startTree(t, `trap '' TERM; sleep 60 & sleep 60 & wait`)
	res, err := NewStopper().Stop(context.Background(), StopRequest{PID: root.PID, StartMS: root.StartMS, Tree: true, Grace: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the parent still runs")
	}
	if len(res.Termed) != 3 || len(res.Killed) != 3 {
		t.Errorf("res = %+v, want 3 termed and 3 killed (the children inherit the ignore)", res)
	}
}

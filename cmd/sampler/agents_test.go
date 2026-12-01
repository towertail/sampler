//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/towertail/sampler/internal/daemon"
	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

func runOnceSample(t *testing.T, args ...string) schema.Sample {
	t.Helper()
	var out, errb bytes.Buffer
	if code := run(args, &out, &errb); code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, errb.String())
	}
	var s schema.Sample
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	return s
}

func TestRunOnceAgentsLive(t *testing.T) {
	cmd := exec.Command("bash", "-c", "exec -a claude sleep 30")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start bash: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	time.Sleep(200 * time.Millisecond)

	s := runOnceSample(t, "--once", "--no-ports")
	if s.Agents == nil {
		t.Fatal("no agents block")
	}
	if s.Agents.Total < 1 {
		t.Skipf("exec -a did not name the process: %+v", s.Agents)
	}
	if s.Agents.Total != s.Agents.Active+s.Agents.Idle.Count {
		t.Errorf("total %d != active %d + idle %d", s.Agents.Total, s.Agents.Active, s.Agents.Idle.Count)
	}
}

func TestRunOnceWritesAgentsCache(t *testing.T) {
	home := daemon.NewHome(filepath.Join(t.TempDir(), ".towertail"))
	old := agentsCacheHome
	agentsCacheHome = func() daemon.Home { return home }
	t.Cleanup(func() { agentsCacheHome = old })

	runOnceSample(t, "--once", "--no-ports")
	st, err := os.Stat(home.AgentsCachePath())
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", st.Mode().Perm())
	}
}

func TestRunOnceNoAgentsWritesNoCache(t *testing.T) {
	home := daemon.NewHome(filepath.Join(t.TempDir(), ".towertail"))
	old := agentsCacheHome
	agentsCacheHome = func() daemon.Home { return home }
	t.Cleanup(func() { agentsCacheHome = old })

	runOnceSample(t, "--once", "--no-ports", "--no-agents")
	if _, err := os.Stat(home.AgentsCachePath()); err == nil {
		t.Error("--no-agents wrote the cache")
	}
}

// startSleep starts a child of the test process. The test ends it on cleanup.
func startSleep(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start sleep: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

// startOf returns the start_ts of pid.
func startOf(t *testing.T, pid int) string {
	t.Helper()
	tbl, err := proctree.Read()
	if err != nil {
		t.Fatal(err)
	}
	e, ok := tbl.Get(int32(pid))
	if !ok {
		t.Fatalf("pid %d is not in the table", pid)
	}
	return proctree.FormatStart(e.StartMS)
}

func TestRunAgentsDetail(t *testing.T) {
	child := startSleep(t)
	time.Sleep(100 * time.Millisecond)

	var out, errb bytes.Buffer
	code := run([]string{"agents", "--pid", strconv.Itoa(os.Getpid()), "--start", startOf(t, os.Getpid()), "--no-proc-cwd"}, &out, &errb)
	if code != 0 {
		t.Fatalf("exit = %d, stdout = %s, stderr = %s", code, out.String(), errb.String())
	}
	var d schema.AgentDetail
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if d.V != schema.AgentDetailVersion || d.PID != int32(os.Getpid()) || d.Error != "" {
		t.Errorf("detail = %+v", d)
	}
	if len(d.Tree) < 2 || d.Tree[0].PID != int32(os.Getpid()) || !slices.ContainsFunc(d.Tree, func(p schema.ProcSample) bool { return p.PID == int32(child.Process.Pid) }) {
		t.Errorf("tree = %+v, want the test process and its child", d.Tree)
	}
	if n := len(d.Chain); n == 0 || d.Chain[n-1].PID != int32(os.Getppid()) || d.Chain[0].PID != 1 {
		t.Errorf("chain = %+v, want pid 1 first and the parent last", d.Chain)
	}
	for _, p := range append(d.Chain, d.Tree...) {
		if p.Cwd != "" {
			t.Errorf("--no-proc-cwd left cwd %q", p.Cwd)
		}
	}
}

func TestRunAgentsReused(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"agents", "--pid", strconv.Itoa(os.Getpid()), "--start", "2001-01-01T00:00:00.000Z"}, &out, &errb)
	if code != 1 {
		t.Fatalf("exit = %d", code)
	}
	var d schema.AgentDetail
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Error == "" || d.PID != int32(os.Getpid()) || d.Chain == nil || d.Tree == nil {
		t.Errorf("detail = %+v", d)
	}
}

func TestRunAgentsBadFlag(t *testing.T) {
	for _, args := range [][]string{
		{"agents", "--start", "2001-01-01T00:00:00.000Z"},
		{"agents", "--pid", "5"},
		{"agents", "--pid", "5", "--start", "yesterday"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v: exit = %d, want 2", args, code)
		}
		var d schema.AgentDetail
		if err := json.Unmarshal(out.Bytes(), &d); err != nil || d.Error == "" {
			t.Errorf("%v: stdout = %q", args, out.String())
		}
	}
}

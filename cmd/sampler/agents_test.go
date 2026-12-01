//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/towertail/sampler/internal/daemon"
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

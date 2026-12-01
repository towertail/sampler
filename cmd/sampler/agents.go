package main

import (
	"context"
	"io/fs"
	"os"
	"runtime"

	"github.com/shirou/gopsutil/v4/process"

	"github.com/towertail/sampler/internal/attrib"
	"github.com/towertail/sampler/internal/collect"
	"github.com/towertail/sampler/internal/daemon"
	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

// agentsCacheHome returns the folder of the one-shot cache. Tests replace it.
var agentsCacheHome = func() daemon.Home { return daemon.NewHome("") }

// agentState holds the attribution engine of one run. In a loop it lives
// as long as the loop, so the detail cache stays warm.
type agentState struct {
	ag      *attrib.Attributor
	home    daemon.Home
	persist bool
	// repos caches the repo roots of one sample.
	repos map[string]string
}

// newAgentState returns the state. async is true for loops: the detail
// then runs in the background. persist keeps the detail cache on disk,
// for the one-shot mode.
func newAgentState(async, persist bool) *agentState {
	s := &agentState{persist: persist}
	sys := attrib.Sys{Home: homeFS(), Run: attrib.ExecRunner{}}
	if runtime.GOOS == "linux" {
		sys.Root = os.DirFS("/")
	}
	agents, drivers := attrib.DefaultProfiles(sys)
	s.ag = attrib.NewAttributor(agents, drivers, attrib.Options{
		Env:   attrib.NewProcEnv(),
		Args:  procArgs,
		Cwd:   procCwd,
		Repo:  s.repo,
		UID:   int32(os.Geteuid()),
		Async: async,
	})
	if persist {
		s.home = agentsCacheHome()
		if f, err := s.home.LoadAgentsCache(); err == nil {
			_ = s.ag.LoadCache(f)
			f.Close()
		}
	}
	return s
}

// homeFS returns the home folder of the sampler user, or nil.
func homeFS() fs.FS {
	h, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return os.DirFS(h)
}

func procArgs(pid int32) []string {
	p, err := process.NewProcess(pid)
	if err != nil {
		return nil
	}
	a, _ := p.CmdlineSlice()
	return a
}

func procCwd(pid int32) string {
	p, err := process.NewProcess(pid)
	if err != nil {
		return ""
	}
	c, _ := p.Cwd()
	return c
}

func (s *agentState) repo(cwd string) string {
	if r, ok := s.repos[cwd]; ok {
		return r
	}
	r := collect.RepoRoots([]string{cwd})[cwd]
	s.repos[cwd] = r
	return r
}

// sample reads the process table, finds the sessions and marks the rows
// of procs. It returns the block and the error lines.
func (s *agentState) sample(ctx context.Context, procs *schema.ProcList, use map[int32]proctree.Usage, noCwd bool) (*schema.AgentList, []string) {
	tbl, err := proctree.Read()
	if err != nil {
		return nil, []string{"agents: " + err.Error()}
	}
	s.repos = map[string]string{}
	res := s.ag.Sample(ctx, tbl, use, noCwd)
	res.Mark(procs.Items)
	return &res.List, nil
}

// close saves the cache in one-shot mode. Else it waits for the detail
// calls that run.
func (s *agentState) close() {
	if !s.persist {
		s.ag.Wait()
		return
	}
	_ = s.home.SaveAgentsCache(s.ag.SaveCache)
}

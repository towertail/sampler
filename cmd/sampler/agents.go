package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/process"
	"github.com/urfave/cli/v3"

	"github.com/towertail/sampler/internal/attrib"
	"github.com/towertail/sampler/internal/collect"
	"github.com/towertail/sampler/internal/daemon"
	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/internal/push"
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
	// repos caches the repo roots of one sample. The sample and the detail
	// calls run in different goroutines.
	mu    sync.Mutex
	repos map[string]string
}

// newAgentState returns the state. async is true for loops: the detail
// then runs in the background. persist keeps the detail cache on disk,
// for the one-shot mode.
func newAgentState(async, persist bool) *agentState {
	s := &agentState{persist: persist, repos: map[string]string{}}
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
		if f, err := os.Open(s.home.AgentsCachePath()); err == nil {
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
	s.mu.Lock()
	r, ok := s.repos[cwd]
	s.mu.Unlock()
	if ok {
		return r
	}
	r = collect.RepoRoots([]string{cwd})[cwd]
	s.mu.Lock()
	s.repos[cwd] = r
	s.mu.Unlock()
	return r
}

// sample reads the process table, finds the sessions and marks the rows
// of procs. It returns the block and the error lines.
func (s *agentState) sample(ctx context.Context, procs *schema.ProcList, use map[int32]proctree.Usage, noCwd bool) (*schema.AgentList, []string) {
	tbl, err := proctree.Read()
	if err != nil {
		return nil, []string{"agents: " + err.Error()}
	}
	s.mu.Lock()
	s.repos = map[string]string{}
	s.mu.Unlock()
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
	_ = s.home.Save(s.home.AgentsCachePath(), s.ag.SaveCache)
}

// detail reads the chain, the tree and the agent of one process. The tree
// rows have a CPU window of collect.SampleWindow. The agent CPU and RSS
// count the owned processes in the tree.
func (s *agentState) detail(ctx context.Context, pid int32, startTS string, noCwd bool) (schema.AgentDetail, error) {
	ms, err := proctree.ParseStart(startTS)
	if err != nil {
		return schema.AgentDetail{}, fmt.Errorf("bad start_ts: %w", err)
	}
	tbl, err := proctree.Read()
	if err != nil {
		return schema.AgentDetail{}, err
	}
	if _, err := tbl.Check(pid, ms); err != nil {
		return schema.AgentDetail{}, err
	}
	chain := tbl.Ancestors(pid)
	slices.Reverse(chain)
	tree := tbl.Subtree(pid)
	slices.Reverse(tree)

	opts := collect.ProcOptions{NoCwd: noCwd}
	treeOpts := opts
	treeOpts.Window = collect.SampleWindow
	treeRows, _ := collect.ProcPIDs(treeOpts, entryPIDs(tree))
	if len(treeRows.Items) == 0 {
		return schema.AgentDetail{}, proctree.ErrGone
	}
	var chainRows []schema.ProcSample
	if len(chain) > 0 {
		list, _ := collect.ProcPIDs(opts, entryPIDs(chain))
		chainRows = inOrder(list.Items, chain)
	}
	use := make(map[int32]proctree.Usage, len(treeRows.Items))
	for _, it := range treeRows.Items {
		use[it.PID] = proctree.Usage{Name: it.Name, CPUPct: it.CPUPct, RSS: it.RSS}
	}
	treeItems := inOrder(treeRows.Items, tree)

	item, owner, err := s.ag.Describe(ctx, tbl, use, pid, ms, noCwd)
	if err != nil {
		return schema.AgentDetail{}, err
	}
	res := attrib.Result{Owner: owner}
	res.Mark(chainRows)
	res.Mark(treeItems)
	return schema.AgentDetail{
		V: schema.AgentDetailVersion, TS: schema.FormatTS(time.Now()),
		PID: pid, StartTS: startTS, Agent: item, Chain: chainRows, Tree: treeItems,
	}, nil
}

func entryPIDs(es []proctree.Entry) []int32 {
	out := make([]int32, len(es))
	for i, e := range es {
		out[i] = e.PID
	}
	return out
}

// inOrder returns the rows in the order of es. It skips the processes
// that the scan lost.
func inOrder(rows []schema.ProcSample, es []proctree.Entry) []schema.ProcSample {
	by := make(map[int32]schema.ProcSample, len(rows))
	for _, r := range rows {
		by[r.PID] = r
	}
	out := make([]schema.ProcSample, 0, len(es))
	for _, e := range es {
		if r, ok := by[e.PID]; ok {
			out = append(out, r)
		}
	}
	return out
}

// detailFn returns the detail function of the push loop. It reads the
// current value of the folder switch at each call.
func (s *agentState) detailFn(sw *procCwdSwitch) push.AgentDetailFn {
	return func(ctx context.Context, pid int32, startTS string) (schema.AgentDetail, error) {
		return s.detail(ctx, pid, startTS, sw.off.Load())
	}
}

// runAgents writes the AgentDetail of --pid as one JSON line. The exit
// code is 0 on success, 1 when the process is gone or the pid has a new
// start time, and 2 for a bad flag. An error line has pid, start_ts and
// error.
func runAgents(ctx context.Context, c *cli.Command, stdout io.Writer) error {
	pid, startTS := int32(c.Int("pid")), c.String("start")
	fail := func(code int, err error) error {
		d := schema.AgentDetail{
			V: schema.AgentDetailVersion, TS: schema.FormatTS(time.Now()),
			PID: pid, StartTS: startTS, Error: err.Error(),
		}
		if werr := writeJSON(stdout, d); werr != nil {
			return werr
		}
		return &exitError{code: code, msg: "agents: " + err.Error()}
	}
	if pid <= 0 {
		return fail(2, errors.New("--pid must be set and above 0"))
	}
	if _, err := proctree.ParseStart(startTS); err != nil {
		return fail(2, fmt.Errorf("--start must be a start_ts like 2026-04-20T19:01:12.000Z: %w", err))
	}
	s := newAgentState(false, true)
	defer s.close()
	d, err := s.detail(ctx, pid, startTS, c.Bool("no-proc-cwd"))
	if err != nil {
		return fail(1, err)
	}
	return writeJSON(stdout, d)
}

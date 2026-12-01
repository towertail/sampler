package attrib

import (
	"maps"
	"slices"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

// root is one agent process: a top-level agent or a sub-agent.
type root struct {
	e    proctree.Entry
	proc Proc
	prof AgentProfile
	// pi is the index of prof in the profile list.
	pi int
	// parent is the pid of the nearest agent root above, or 0.
	parent int32
	// top is the pid of the top-level root of the session.
	top   int32
	agent Agent
	// stack is set on top-level roots only.
	stack stack

	cpu   float64
	rss   int64
	procs int
	best  *schema.AgentTop
}

func (r *root) key() procKey { return procKey{r.e.PID, r.e.StartMS} }

// stack is the driver stack of a session, outer to inner. profs holds
// nil for a layer that the engine adds itself.
type stack struct {
	layers  []Layer
	uids    []int32
	profs   []DriverProfile
	ranks   []int
	primary int
}

// sortByRank orders the layers by rank, lowest first.
func (st *stack) sortByRank() {
	idx := make([]int, len(st.layers))
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(a, b int) int { return st.ranks[a] - st.ranks[b] })
	var out stack
	for _, i := range idx {
		out.add(st.layers[i], st.uids[i], st.profs[i], st.ranks[i])
	}
	*st = out
}

func (st *stack) add(l Layer, uid int32, d DriverProfile, rank int) {
	st.layers = append(st.layers, l)
	st.uids = append(st.uids, uid)
	st.profs = append(st.profs, d)
	st.ranks = append(st.ranks, rank)
}

// scanned is the state of one Sample call.
type scanned struct {
	roots map[int32]*root
	// order lists the roots by pid.
	order []*root
	owner map[int32]int32
	use   map[int32]proctree.Usage
	env   map[int32]Env
	tbl   proctree.Table
}

// scan finds the roots, the owners, the session context, the driver
// stacks and the usage of one table.
func (t *Attributor) scan(tbl proctree.Table, use map[int32]proctree.Usage) *scanned {
	s := &scanned{
		roots: map[int32]*root{},
		owner: map[int32]int32{},
		use:   use,
		env:   map[int32]Env{},
		tbl:   tbl,
	}
	t.findRoots(s)
	t.assignOwners(s)
	for _, r := range s.order {
		t.readSession(s, r)
		if r.parent == 0 {
			r.stack = t.findStack(s, r)
		}
	}
	t.addUsage(s)
	return s
}

func (t *Attributor) findRoots(s *scanned) {
	cand := map[int32]*root{}
	var order []*root
	for _, e := range s.tbl.All() {
		p := t.proc(e)
		for i, ap := range t.agents {
			if ap.Match(p) {
				r := &root{e: e, proc: p, prof: ap, pi: i, top: e.PID}
				cand[e.PID] = r
				order = append(order, r)
				break
			}
		}
	}
	// A process whose parent is an agent of the same kind is part of the
	// parent session, for example the native binary of a node wrapper.
	for _, r := range order {
		if par, ok := cand[r.e.PPID]; ok && r.e.PPID != r.e.PID && kindOf(par) == kindOf(r) {
			continue
		}
		s.roots[r.e.PID] = r
		s.order = append(s.order, r)
	}
}

// kindOf returns the agent kind of a root before Session runs.
func kindOf(r *root) string {
	if k, ok := r.prof.(interface{ KindOf(Proc) string }); ok {
		return k.KindOf(r.proc)
	}
	return r.prof.Kind()
}

// proc returns the view of e. The args func is set only for hinted names.
func (t *Attributor) proc(e proctree.Entry) Proc {
	p := Proc{Entry: e}
	if len(t.argNames) > 0 {
		if _, ok := t.argNames[normName(e.Name)]; ok {
			p.args = t.argsFunc(e)
		}
	}
	return p
}

// argsFunc returns a reader that asks opts.Args one time for each (pid, start).
func (t *Attributor) argsFunc(e proctree.Entry) func() []string {
	k := procKey{e.PID, e.StartMS}
	return func() []string {
		t.mu.Lock()
		a, ok := t.args[k]
		t.mu.Unlock()
		if ok || t.opts.Args == nil {
			return a
		}
		a = t.opts.Args(e.PID)
		t.mu.Lock()
		t.args[k] = a
		t.mu.Unlock()
		return a
	}
}

// assignOwners gives each process to its nearest agent root. A root under
// another root is a sub-agent.
func (t *Attributor) assignOwners(s *scanned) {
	for _, r := range s.order {
		s.owner[r.e.PID] = r.e.PID
	}
	for _, r := range s.order {
		todo := slices.Clone(s.tbl.Children(r.e.PID))
		for len(todo) > 0 {
			c := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			if sub, ok := s.roots[c]; ok {
				if sub.parent == 0 && c != r.e.PID {
					sub.parent = r.e.PID
				}
				continue
			}
			if _, seen := s.owner[c]; seen {
				continue
			}
			s.owner[c] = r.e.PID
			todo = append(todo, s.tbl.Children(c)...)
		}
	}
	for _, r := range s.order {
		for n := 0; n < len(s.order); n++ {
			p := s.roots[r.top].parent
			if p == 0 {
				break
			}
			r.top = p
		}
	}
}

// envOf reads the env of a process one time for each sample. The sampler
// skips the processes of other users, unless it runs as root.
func (t *Attributor) envOf(s *scanned, e proctree.Entry) Env {
	if env, ok := s.env[e.PID]; ok {
		return env
	}
	var env Env
	if len(t.keys) > 0 && (t.opts.UID <= 0 || e.UID < 0 || e.UID == t.opts.UID) {
		env = t.opts.Env.Read(e.PID, t.keys)
	}
	s.env[e.PID] = env
	return env
}

// readSession calls Session of the profile of a root.
func (t *Attributor) readSession(s *scanned, r *root) {
	r.proc.cwd = t.cwdFunc(r.e.PID)
	var env Env
	if keys := t.agentKeys[r.pi]; len(keys) > 0 {
		env = t.envOf(s, r.e).only(keys)
	}
	a := r.prof.Session(r.proc, env)
	if a.Kind == "" {
		a.Kind = r.prof.Kind()
	}
	a.PID, a.StartMS = r.e.PID, r.e.StartMS
	if a.Cwd == "" {
		a.Cwd = r.proc.Cwd()
	}
	r.agent = a
}

// cwdFunc returns a reader that asks opts.Cwd one time.
func (t *Attributor) cwdFunc(pid int32) func() string {
	var (
		done bool
		cwd  string
	)
	return func() string {
		if !done {
			done = true
			if t.opts.Cwd != nil {
				cwd = t.opts.Cwd(pid)
			}
		}
		return cwd
	}
}

// findStack walks from the parent of r up to pid 1. Each driver profile
// claims at most one layer, the first match from the inside out. A profile
// sees the env as the agent has it, with the missing keys filled from the
// ancestors up to this one. A marker such as ORCA_TERMINAL_HANDLE is set
// on the shell and the agent, not on the app that owns the terminal. The
// env of a system shell is not readable on macOS.
func (t *Attributor) findStack(s *scanned, r *root) stack {
	anc := s.tbl.Ancestors(r.e.PID)
	claimed := make([]bool, len(t.drivers))
	left := len(t.drivers)
	var path Env
	if t.driverEnv {
		path = t.envOf(s, r.e)
	}
	var st stack // inner to outer while we walk
	for _, ae := range anc {
		if left == 0 {
			break
		}
		if t.driverEnv {
			path = overlay(path, t.envOf(s, ae))
		}
		p := t.proc(ae)
		var hits stack
		for i, d := range t.drivers {
			if claimed[i] {
				continue
			}
			var env Env
			if keys := t.driverKeys[i]; len(keys) > 0 {
				env = path.only(keys)
			}
			l, ok := d.Match(p, env)
			if !ok {
				continue
			}
			claimed[i] = true
			left--
			if l.Kind == "" {
				l.Kind = d.Kind()
			}
			l.PID, l.StartMS = ae.PID, ae.StartMS
			hits.add(l, ae.UID, d, d.Rank())
		}
		// On one process, the higher rank is the outer layer.
		hits.sortByRank()
		for i := range hits.layers {
			st.add(hits.layers[i], hits.uids[i], hits.profs[i], hits.ranks[i])
		}
	}
	st = dropRankZero(st)
	if len(st.layers) == 0 {
		if l, uid, ok := detachedLayer(r.e, anc); ok {
			st.add(l, uid, nil, 0)
		}
	}
	// Primary: the highest rank, and the inner layer on a tie.
	best := -1
	for i, rk := range st.ranks {
		if best < 0 || rk > st.ranks[best] {
			best = i
		}
	}
	slices.Reverse(st.layers)
	slices.Reverse(st.uids)
	slices.Reverse(st.profs)
	slices.Reverse(st.ranks)
	st.primary = -1
	if best >= 0 {
		st.primary = len(st.layers) - 1 - best
	}
	return st
}

// overlay returns base with the keys of extra that base lacks. It never
// changes its arguments.
func overlay(base, extra Env) Env {
	out := base
	for k, v := range extra {
		if _, ok := base[k]; ok {
			continue
		}
		if len(out) == len(base) {
			out = make(Env, len(base)+len(extra))
			maps.Copy(out, base)
		}
		out[k] = v
	}
	return out
}

// dropRankZero removes the rank 0 layers when a layer with rank > 0 exists.
func dropRankZero(st stack) stack {
	if !slices.ContainsFunc(st.ranks, func(r int) bool { return r > 0 }) {
		return st
	}
	var out stack
	for i, r := range st.ranks {
		if r > 0 {
			out.add(st.layers[i], st.uids[i], st.profs[i], r)
		}
	}
	return out
}

// detachedLayer is the layer of an agent with no driver: the first
// ancestor that has the init process as parent, or the root itself.
func detachedLayer(e proctree.Entry, anc []proctree.Entry) (Layer, int32, bool) {
	for _, a := range anc {
		if a.PPID <= 1 {
			return Layer{Kind: KindDetached, PID: a.PID, StartMS: a.StartMS}, a.UID, true
		}
	}
	if len(anc) == 0 && e.PPID <= 1 {
		return Layer{Kind: KindDetached, PID: e.PID, StartMS: e.StartMS}, e.UID, true
	}
	return Layer{}, 0, false
}

// addUsage sums the usage of the owned processes into the roots.
func (t *Attributor) addUsage(s *scanned) {
	for pid, rp := range s.owner {
		r := s.roots[rp]
		r.procs++
		u, ok := s.use[pid]
		if !ok {
			continue
		}
		r.cpu += u.CPUPct
		r.rss += u.RSS
		if u.CPUPct > 0 && (r.best == nil || u.CPUPct > r.best.CPUPct ||
			u.CPUPct == r.best.CPUPct && pid < r.best.PID) {
			name := u.Name
			if name == "" {
				e, _ := s.tbl.Get(pid)
				name = e.Name
			}
			r.best = &schema.AgentTop{PID: pid, Name: name, CPUPct: u.CPUPct}
		}
	}
}

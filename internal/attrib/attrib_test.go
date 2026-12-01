package attrib

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

const testUID = 501

// ent makes a table entry. The start time follows the pid.
func ent(pid, ppid int32, name string) proctree.Entry {
	return proctree.Entry{PID: pid, PPID: ppid, Name: name, StartMS: int64(pid)*1000 + 1, UID: testUID}
}

func table(es ...proctree.Entry) proctree.Table { return proctree.NewTable(es) }

func usage(m map[int32]float64) map[int32]proctree.Usage {
	out := map[int32]proctree.Usage{}
	for pid, cpu := range m {
		out[pid] = proctree.Usage{Name: fmt.Sprintf("p%d", pid), CPUPct: cpu, RSS: 10_000_000}
	}
	return out
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newClock() *fakeClock { return &fakeClock{now: time.Unix(1_800_000_000, 0)} }

// fakeAgent matches the process name "claude".
type fakeAgent struct {
	keys     []string
	argNames []string
	session  func(p Proc, env Env) Agent
	detail   func(ctx context.Context, a Agent) Agent

	mu          sync.Mutex
	sessionPIDs []int32
	detailPIDs  []int32
	detailCwd   []string
}

func (f *fakeAgent) Kind() string       { return "fake" }
func (f *fakeAgent) EnvKeys() []string  { return f.keys }
func (f *fakeAgent) ArgNames() []string { return f.argNames }

func (f *fakeAgent) Match(p Proc) bool {
	p.Args()
	return p.Name == "claude"
}

func (f *fakeAgent) Session(p Proc, env Env) Agent {
	f.mu.Lock()
	f.sessionPIDs = append(f.sessionPIDs, p.PID)
	f.mu.Unlock()
	if f.session != nil {
		return f.session(p, env)
	}
	return Agent{Title: fmt.Sprintf("t%d", p.PID)}
}

func (f *fakeAgent) Detail(ctx context.Context, a Agent) Agent {
	f.mu.Lock()
	f.detailPIDs = append(f.detailPIDs, a.PID)
	f.detailCwd = append(f.detailCwd, a.Cwd)
	f.mu.Unlock()
	if f.detail != nil {
		return f.detail(ctx, a)
	}
	return a
}

func (f *fakeAgent) detailCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.detailPIDs)
}

func (f *fakeAgent) sessionCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sessionPIDs)
}

// fakeDriver matches the process name of its kind.
type fakeDriver struct {
	kind string
	rank int
}

func (f fakeDriver) Kind() string      { return f.kind }
func (f fakeDriver) Rank() int         { return f.rank }
func (f fakeDriver) EnvKeys() []string { return nil }
func (f fakeDriver) Match(p Proc, _ Env) (Layer, bool) {
	return Layer{Ctx: map[string]string{"name": p.Name}}, p.Name == f.kind
}
func (f fakeDriver) Detail(_ context.Context, l Layer) Layer { return l }

func newEngine(a *fakeAgent, drivers []DriverProfile, o Options) *Attributor {
	if o.UID == 0 {
		o.UID = testUID
	}
	return NewAttributor([]AgentProfile{a}, drivers, o)
}

func sample(t *Attributor, tbl proctree.Table, use map[int32]proctree.Usage) Result {
	return t.Sample(context.Background(), tbl, use, false)
}

func TestSampleOwnsNearestRoot(t *testing.T) {
	tbl := table(
		ent(1, 0, "launchd"),
		ent(50, 1, "Orca"),
		ent(60, 50, "bash"),
		ent(62092, 60, "claude"),
		ent(62100, 62092, "bash"),
		ent(62200, 62100, "swift-test"),
		ent(69924, 62200, "swiftpm-testing"),
	)
	use := usage(map[int32]float64{50: 3, 60: 0.5, 62092: 0.4, 62100: 0.1, 62200: 0.8, 69924: 481.3})
	res := sample(newEngine(&fakeAgent{}, nil, Options{}), tbl, use)

	if res.Owner[69924] != 62092 {
		t.Errorf("Owner[69924] = %d, want 62092", res.Owner[69924])
	}
	if _, ok := res.Owner[60]; ok {
		t.Error("the parent bash must not be owned")
	}
	if len(res.List.Items) != 1 {
		t.Fatalf("got %d items, want 1", len(res.List.Items))
	}
	it := res.List.Items[0]
	if it.PID != 62092 || it.CPUPct != 482.6 || it.Procs != 4 {
		t.Errorf("item = %+v", it)
	}
	if it.Top == nil || it.Top.PID != 69924 || it.Top.Name != "p69924" {
		t.Errorf("top = %+v", it.Top)
	}
}

func TestSampleSubAgent(t *testing.T) {
	tbl := table(
		ent(1, 0, "launchd"),
		ent(100, 1, "claude"),
		ent(110, 100, "bash"),
		ent(200, 110, "claude"),
		ent(210, 200, "node"),
	)
	use := usage(map[int32]float64{100: 6, 110: 1, 200: 1, 210: 50})
	res := sample(newEngine(&fakeAgent{}, nil, Options{}), tbl, use)
	if res.List.Total != 1 || res.List.Active != 1 {
		t.Errorf("total = %d, active = %d, want 1, 1", res.List.Total, res.List.Active)
	}
	byPID := map[int32]schema.AgentItem{}
	for _, it := range res.List.Items {
		byPID[it.PID] = it
	}
	if len(byPID) != 2 {
		t.Fatalf("got %d items, want 2", len(byPID))
	}
	sub, parent := byPID[200], byPID[100]
	if sub.ParentPID != 100 || parent.ParentPID != 0 {
		t.Errorf("parent_pid: sub %d, parent %d", sub.ParentPID, parent.ParentPID)
	}
	if sub.CPUPct != 51 || parent.CPUPct != 7 {
		t.Errorf("cpu: sub %v, parent %v", sub.CPUPct, parent.CPUPct)
	}
	if res.Owner[210] != 200 || res.Owner[110] != 100 {
		t.Errorf("owner = %v", res.Owner)
	}
	if res.List.CPUPct != 58 {
		t.Errorf("list cpu = %v, want 58", res.List.CPUPct)
	}
}

func idleTable(n int) (proctree.Table, map[int32]proctree.Usage) {
	es := []proctree.Entry{ent(1, 0, "launchd")}
	use := map[int32]proctree.Usage{}
	for i := 0; i < n; i++ {
		pid := int32(1000 + i)
		e := ent(pid, 1, "claude")
		es = append(es, e)
		use[pid] = proctree.Usage{CPUPct: 0.01 * float64(i+1), RSS: 10_000_000}
	}
	return table(es...), use
}

func TestSampleIdleRollUp(t *testing.T) {
	es := []proctree.Entry{ent(1, 0, "launchd"), ent(2, 1, "zsh")}
	es[1].TTY = "ttys001"
	use := map[int32]proctree.Usage{}
	for i := 0; i < 3; i++ {
		pid := int32(100 + i)
		es = append(es, ent(pid, 2, "claude"))
		use[pid] = proctree.Usage{CPUPct: 1, RSS: 10_000_000}
	}
	res := sample(newEngine(&fakeAgent{}, []DriverProfile{NewShell(), NewDetached()}, Options{}), table(es...), use)
	l := res.List
	if len(l.Items) != 0 || l.Idle.Count != 3 || l.Total != l.Active+l.Idle.Count {
		t.Fatalf("list = %+v", l)
	}
	if len(l.Idle.Items) != 3 {
		t.Fatalf("got %d idle rows", len(l.Idle.Items))
	}
	for _, row := range l.Idle.Items {
		if row.Session == nil || row.Session.Title == "" || row.Driver != "shell" {
			t.Errorf("idle row = %+v", row)
		}
	}
	if l.Idle.CPUPct != 3 || l.Idle.RSS != 30_000_000 || l.CPUPct != 3 {
		t.Errorf("sums: %+v", l)
	}
}

func TestSampleIdleItemsCap(t *testing.T) {
	tbl, use := idleTable(150)
	res := sample(newEngine(&fakeAgent{}, nil, Options{}), tbl, use)
	l := res.List
	if l.Idle.Count != 150 || l.Total != 150 {
		t.Errorf("count = %d, total = %d", l.Idle.Count, l.Total)
	}
	if len(l.Idle.Items) != MaxIdleItems {
		t.Fatalf("got %d idle rows, want %d", len(l.Idle.Items), MaxIdleItems)
	}
	if l.Idle.Items[0].CPUPct != 1.5 || l.Idle.Items[0].PID != 1149 {
		t.Errorf("first row = %+v", l.Idle.Items[0])
	}
	if !slices.IsSortedFunc(l.Idle.Items, func(a, b schema.AgentIdleItem) int {
		return cmpDesc(a.CPUPct, b.CPUPct, a.PID, b.PID)
	}) {
		t.Error("idle rows are not sorted by CPU")
	}
}

func TestSampleFullContextEachSample(t *testing.T) {
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"))
	use := usage(map[int32]float64{100: 50})
	eng := newEngine(&fakeAgent{}, nil, Options{})
	for i := 0; i < 2; i++ {
		res := sample(eng, tbl, use)
		if len(res.List.Items) != 1 {
			t.Fatalf("sample %d: %d items", i, len(res.List.Items))
		}
		it := res.List.Items[0]
		if it.Session == nil || it.Session.Title != "t100" || len(it.Drivers) != 1 {
			t.Errorf("sample %d: item = %+v", i, it)
		}
	}
}

func TestSampleThresholds(t *testing.T) {
	es := []proctree.Entry{ent(1, 0, "launchd")}
	use := map[int32]proctree.Usage{}
	add := func(pid int32, cpu float64, rss int64) {
		es = append(es, ent(pid, 1, "claude"))
		use[pid] = proctree.Usage{CPUPct: cpu, RSS: rss}
	}
	add(100, 5.0, 1)
	add(200, 4.9, 499_000_000)
	add(300, 0, 500_000_000)
	res := sample(newEngine(&fakeAgent{}, nil, Options{}), table(es...), use)
	var got []int32
	for _, it := range res.List.Items {
		got = append(got, it.PID)
	}
	slices.Sort(got)
	if !slices.Equal(got, []int32{100, 300}) {
		t.Errorf("items = %v, want [100 300]", got)
	}
	if res.List.Idle.Count != 1 || res.List.Idle.Items[0].PID != 200 {
		t.Errorf("idle = %+v", res.List.Idle)
	}
}

func layerKinds(it schema.AgentItem) []string {
	var out []string
	for _, d := range it.Drivers {
		out = append(out, d.Kind)
	}
	return out
}

func TestSampleDriverStackAndPrimary(t *testing.T) {
	tbl := table(
		ent(1, 0, "launchd"),
		ent(10, 1, "outer"),
		ent(20, 10, "inner"),
		ent(30, 20, "claude"),
	)
	use := usage(map[int32]float64{30: 50})
	run := func(outer, inner int) schema.AgentItem {
		drivers := []DriverProfile{fakeDriver{"outer", outer}, fakeDriver{"inner", inner}}
		return sample(newEngine(&fakeAgent{}, drivers, Options{}), tbl, use).List.Items[0]
	}

	it := run(80, 20)
	if !slices.Equal(layerKinds(it), []string{"outer", "inner"}) {
		t.Errorf("stack = %v, want outer to inner", layerKinds(it))
	}
	if !it.Drivers[0].Primary || it.Drivers[1].Primary {
		t.Errorf("primary: %+v", it.Drivers)
	}
	if it.Drivers[0].PID != 10 || it.Drivers[0].StartTS == "" || it.Drivers[0].Ctx["name"] != "outer" {
		t.Errorf("driver = %+v", it.Drivers[0])
	}

	it = run(50, 50)
	if it.Drivers[0].Primary || !it.Drivers[1].Primary {
		t.Errorf("on a tie the inner layer is primary: %+v", it.Drivers)
	}
}

func TestSampleEachProfileOneLayer(t *testing.T) {
	outer, inner := ent(10, 1, "bash"), ent(20, 10, "bash")
	outer.TTY, inner.TTY = "ttys001", "ttys002"
	tbl := table(ent(1, 0, "launchd"), outer, inner, ent(30, 20, "claude"))
	res := sample(newEngine(&fakeAgent{}, []DriverProfile{NewShell()}, Options{}), tbl, usage(map[int32]float64{30: 50}))
	it := res.List.Items[0]
	if len(it.Drivers) != 1 || it.Drivers[0].PID != 20 || it.Drivers[0].Ctx["tty"] != "ttys002" {
		t.Errorf("drivers = %+v", it.Drivers)
	}
}

func TestSampleShellNeedsTTY(t *testing.T) {
	if _, ok := NewShell().Match(Proc{Entry: ent(10, 1, "bash")}, nil); ok && runtime.GOOS != "windows" {
		t.Error("a shell with no tty must not match on unix")
	}
	if _, ok := NewShell().Match(Proc{Entry: ent(10, 1, "node")}, nil); ok {
		t.Error("node is not a shell")
	}
}

func TestSampleDetachedWhenNoLayer(t *testing.T) {
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"))
	use := usage(map[int32]float64{100: 50})
	for name, drivers := range map[string][]DriverProfile{
		"engine only": nil,
		"profile":     {NewShell(), NewDetached()},
	} {
		it := sample(newEngine(&fakeAgent{}, drivers, Options{}), tbl, use).List.Items[0]
		if len(it.Drivers) != 1 || it.Drivers[0].Kind != "detached" || !it.Drivers[0].Primary {
			t.Errorf("%s: drivers = %+v", name, it.Drivers)
		}
	}

	// A shell layer replaces the detached layer.
	sh := ent(10, 1, "zsh")
	sh.TTY = "ttys001"
	tbl = table(ent(1, 0, "launchd"), sh, ent(100, 10, "claude"))
	it := sample(newEngine(&fakeAgent{}, []DriverProfile{NewShell(), NewDetached()}, Options{}), tbl, use).List.Items[0]
	if !slices.Equal(layerKinds(it), []string{"shell"}) {
		t.Errorf("layers = %v, want [shell]", layerKinds(it))
	}
}

func TestSampleNoCwd(t *testing.T) {
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"))
	use := usage(map[int32]float64{100: 50})
	opts := Options{
		Cwd:  func(int32) string { return "/work/x" },
		Repo: func(string) string { return "/work" },
	}
	for _, noCwd := range []bool{false, true} {
		fa := &fakeAgent{}
		var sessionCwd string
		fa.session = func(p Proc, _ Env) Agent { sessionCwd = p.Cwd(); return Agent{} }
		res := newEngine(fa, nil, opts).Sample(context.Background(), tbl, use, noCwd)
		it := res.List.Items[0]
		if noCwd && (it.Cwd != "" || it.Repo != "") {
			t.Errorf("noCwd: cwd %q repo %q", it.Cwd, it.Repo)
		}
		if !noCwd && (it.Cwd != "/work/x" || it.Repo != "/work") {
			t.Errorf("cwd %q repo %q", it.Cwd, it.Repo)
		}
		if sessionCwd != "/work/x" {
			t.Errorf("noCwd=%v: Session saw cwd %q", noCwd, sessionCwd)
		}
		if fa.detailCalls() != 1 || fa.detailCwd[0] != "/work/x" {
			t.Errorf("noCwd=%v: Detail cwd = %v", noCwd, fa.detailCwd)
		}
	}
}

func TestSampleArgsOnlyForHintNames(t *testing.T) {
	es := []proctree.Entry{ent(1, 0, "launchd")}
	for i := 0; i < 50; i++ {
		es = append(es, ent(int32(100+i), 1, "p"))
	}
	es = append(es, ent(500, 1, "node"), ent(501, 1, "node"))
	var calls atomic.Int32
	eng := newEngine(&fakeAgent{argNames: []string{"node"}}, nil, Options{
		Args: func(int32) []string { calls.Add(1); return []string{"node", "x.js"} },
	})
	tbl := table(es...)
	sample(eng, tbl, nil)
	if calls.Load() != 2 {
		t.Errorf("Args calls = %d, want 2", calls.Load())
	}
	sample(eng, tbl, nil)
	if calls.Load() != 2 {
		t.Errorf("Args calls after the second sample = %d, want 2", calls.Load())
	}
}

func TestSampleCallsSessionEachSample(t *testing.T) {
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"), ent(200, 1, "claude"))
	fa := &fakeAgent{}
	eng := newEngine(fa, nil, Options{})
	sample(eng, tbl, nil)
	sample(eng, tbl, nil)
	if fa.sessionCalls() != 4 {
		t.Errorf("Session calls = %d, want 4", fa.sessionCalls())
	}
}

func titleDetail(_ context.Context, a Agent) Agent {
	a.Title = "detailed"
	return a
}

func TestSampleDetailOnceThenCache(t *testing.T) {
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"))
	clk := newClock()
	fa := &fakeAgent{
		detail:  titleDetail,
		session: func(Proc, Env) Agent { return Agent{} },
	}
	eng := newEngine(fa, nil, Options{Now: clk.Now, TTL: time.Minute})

	res := sample(eng, tbl, usage(map[int32]float64{100: 50}))
	if fa.detailCalls() != 1 {
		t.Fatalf("Detail calls = %d, want 1", fa.detailCalls())
	}
	if res.List.Items[0].Session == nil || res.List.Items[0].Session.Title != "detailed" {
		t.Errorf("item = %+v", res.List.Items[0])
	}
	res = sample(eng, tbl, usage(map[int32]float64{100: 50}))
	if fa.detailCalls() != 1 {
		t.Errorf("Detail calls = %d after the second sample, want 1", fa.detailCalls())
	}
	if res.List.Items[0].Session.Title != "detailed" {
		t.Error("the cached detail is missing")
	}
	clk.Add(time.Minute)
	sample(eng, tbl, nil)
	if fa.detailCalls() != 2 {
		t.Errorf("Detail calls = %d after the TTL, want 2", fa.detailCalls())
	}
}

func TestSampleDetailFreshWins(t *testing.T) {
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"))
	fa := &fakeAgent{
		detail:  titleDetail,
		session: func(Proc, Env) Agent { return Agent{Title: "fresh"} },
	}
	res := sample(newEngine(fa, nil, Options{}), tbl, usage(map[int32]float64{100: 50}))
	if got := res.List.Items[0].Session.Title; got != "fresh" {
		t.Errorf("title = %q, want the fresh value", got)
	}
}

func TestSampleDetailAsync(t *testing.T) {
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"))
	use := usage(map[int32]float64{100: 50})
	fa := &fakeAgent{
		detail:  titleDetail,
		session: func(Proc, Env) Agent { return Agent{} },
	}
	eng := newEngine(fa, nil, Options{Async: true})
	res := sample(eng, tbl, use)
	if res.List.Items[0].Session != nil {
		t.Errorf("the first sample has a session: %+v", res.List.Items[0].Session)
	}
	eng.Wait()
	res = sample(eng, tbl, use)
	if res.List.Items[0].Session == nil || res.List.Items[0].Session.Title != "detailed" {
		t.Errorf("the next sample has no title: %+v", res.List.Items[0])
	}
	if fa.detailCalls() != 1 {
		t.Errorf("Detail calls = %d, want 1", fa.detailCalls())
	}
}

func TestSampleDetailBudget(t *testing.T) {
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"))
	fa := &fakeAgent{detail: func(ctx context.Context, a Agent) Agent {
		select {
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
		}
		return a
	}}
	eng := newEngine(fa, nil, Options{Budget: 200 * time.Millisecond})
	start := time.Now()
	sample(eng, tbl, usage(map[int32]float64{100: 50}))
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Errorf("Sample took %v, want less than 300ms", d)
	}
}

func TestSampleDetailOnlySameUser(t *testing.T) {
	e := ent(100, 1, "claude")
	e.UID = 0
	tbl := table(ent(1, 0, "launchd"), e)
	fa := &fakeAgent{}
	sample(newEngine(fa, nil, Options{UID: testUID}), tbl, nil)
	if fa.detailCalls() != 0 {
		t.Errorf("Detail calls = %d, want 0", fa.detailCalls())
	}
}

func TestSampleDetailFailureCached(t *testing.T) {
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"))
	clk := newClock()
	fa := &fakeAgent{detail: func(context.Context, Agent) Agent { panic("boom") }}
	eng := newEngine(fa, nil, Options{Now: clk.Now})
	sample(eng, tbl, nil)
	sample(eng, tbl, nil)
	if fa.detailCalls() != 1 {
		t.Errorf("Detail calls = %d, want 1", fa.detailCalls())
	}
	clk.Add(defaultTTL)
	sample(eng, tbl, nil)
	if fa.detailCalls() != 2 {
		t.Errorf("Detail calls after the TTL = %d, want 2", fa.detailCalls())
	}
}

func TestSamplePrunesCache(t *testing.T) {
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"))
	eng := newEngine(&fakeAgent{}, nil, Options{})
	sample(eng, tbl, nil)
	if len(eng.cache) != 1 {
		t.Fatalf("cache has %d entries, want 1", len(eng.cache))
	}
	sample(eng, table(ent(1, 0, "launchd")), nil)
	if len(eng.cache) != 0 {
		t.Errorf("cache has %d entries, want 0", len(eng.cache))
	}
}

func TestSamplePidReuse(t *testing.T) {
	fa := &fakeAgent{}
	eng := newEngine(fa, nil, Options{})
	sample(eng, table(ent(1, 0, "launchd"), ent(100, 1, "claude")), nil)
	e := ent(100, 1, "claude")
	e.StartMS += 5000
	sample(eng, table(ent(1, 0, "launchd"), e), nil)
	if fa.detailCalls() != 2 {
		t.Errorf("Detail calls = %d, want 2", fa.detailCalls())
	}
	if len(eng.cache) != 1 {
		t.Errorf("cache has %d entries, want 1", len(eng.cache))
	}
}

func TestDescribe(t *testing.T) {
	tbl := table(
		ent(1, 0, "launchd"),
		ent(100, 1, "claude"),
		ent(110, 100, "bash"),
		ent(120, 1, "other"),
	)
	fa := &fakeAgent{detail: titleDetail, session: func(Proc, Env) Agent { return Agent{} }}
	eng := newEngine(fa, nil, Options{})
	ctx := context.Background()

	it, owner, err := eng.Describe(ctx, tbl, nil, 110, 0, false)
	if err != nil || it == nil {
		t.Fatalf("Describe = %v, %v", it, err)
	}
	if it.PID != 100 || it.Session == nil || it.Session.Title != "detailed" || len(it.Drivers) != 1 {
		t.Errorf("item = %+v", it)
	}
	if owner[110] != 100 {
		t.Errorf("owner = %v", owner)
	}
	if _, _, err := eng.Describe(ctx, tbl, nil, 100, 12345, false); err != proctree.ErrReused {
		t.Errorf("wrong start: err = %v, want ErrReused", err)
	}
	if _, _, err := eng.Describe(ctx, tbl, nil, 999, 0, false); err != proctree.ErrGone {
		t.Errorf("missing pid: err = %v, want ErrGone", err)
	}
	if it, own, err := eng.Describe(ctx, tbl, nil, 120, 0, false); it != nil || err != nil || own == nil {
		t.Errorf("no agent: got %v, %v", it, err)
	}
	// Describe runs Detail each time and keeps no cache.
	eng.Describe(ctx, tbl, nil, 100, 0, false)
	if fa.detailCalls() != 2 || len(eng.cache) != 0 {
		t.Errorf("Detail calls = %d, cache = %d", fa.detailCalls(), len(eng.cache))
	}
}

func TestEnvReadIsPerProfile(t *testing.T) {
	var asked [][]string
	rd := fakeEnv(func(pid int32, keys []string) Env {
		asked = append(asked, keys)
		return Env{"A": "1", "B": "2"}
	})
	var got Env
	fa := &fakeAgent{keys: []string{"A"}, session: func(_ Proc, env Env) Agent { got = env; return Agent{} }}
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "claude"))
	NewAttributor([]AgentProfile{fa}, []DriverProfile{fakeDriver{"x", 1}}, Options{Env: rd, UID: testUID}).
		Sample(context.Background(), tbl, nil, false)
	if len(got) != 1 || got["A"] != "1" {
		t.Errorf("profile env = %v, want only A", got)
	}
	if len(asked) != 1 || !slices.Equal(asked[0], []string{"A"}) {
		t.Errorf("env reads = %v", asked)
	}
}

type fakeEnv func(pid int32, keys []string) Env

func (f fakeEnv) Read(pid int32, keys []string) Env { return f(pid, keys) }

func BenchmarkAttributorSample(b *testing.B) {
	es, use := benchTable()
	tbl := table(es...)
	agents, drivers := DefaultProfiles(Sys{})
	eng := NewAttributor(agents, drivers, Options{
		Env:  fakeEnv(func(int32, []string) Env { return Env{} }),
		Args: func(int32) []string { return []string{"aider", "--model", "x"} },
		Cwd:  func(int32) string { return "/work" },
		UID:  testUID,
	})
	ctx := context.Background()
	res := eng.Sample(ctx, tbl, use, false)
	eng.Wait()
	if len(res.List.Items)+res.List.Idle.Count < 36 {
		b.Fatalf("bench table has too few sessions: %+v", res.List)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		eng.Sample(ctx, tbl, use, false)
	}
}

// benchTable makes 1,000 processes. 36 are agents (one is a sub-agent) and
// each has a chain of depth 6: term, shell, shell, agent, child, helper.
func benchTable() ([]proctree.Entry, map[int32]proctree.Usage) {
	es := []proctree.Entry{ent(1, 0, "launchd")}
	use := map[int32]proctree.Usage{}
	next := int32(100)
	add := func(ppid int32, name, tty string, cpu float64) int32 {
		e := ent(next, ppid, name)
		e.TTY = tty
		es = append(es, e)
		use[next] = proctree.Usage{Name: name, CPUPct: cpu, RSS: 20_000_000}
		next++
		return e.PID
	}
	var prev int32
	for i := 0; i < 36; i++ {
		term := add(1, "term", "", 1)
		sh1 := add(term, "bash", "ttys001", 0)
		sh2 := add(sh1, "zsh", "ttys002", 0)
		agent := add(sh2, "aider", "ttys002", float64(i%7))
		if i == 35 {
			agent = add(prev, "aider", "ttys002", 2) // sub-agent
		}
		child := add(agent, "node", "", 3)
		add(child, "helper", "", float64(i%5)*2)
		prev = agent
	}
	for len(es) < 1000 {
		add(1, "daemon", "", 0.1)
	}
	return es, use
}

// kindNamed matches one process name and gives one kind.
func newKindAgent(kind, name string) *kindNamed { return &kindNamed{name: name, kind: kind} }

type kindNamed struct {
	fakeAgent
	name, kind string
}

func (k *kindNamed) Kind() string      { return k.kind }
func (k *kindNamed) Match(p Proc) bool { return p.Name == k.name }

func TestSameKindChildIsNotSubAgent(t *testing.T) {
	tbl := table(
		ent(1, 0, "launchd"),
		ent(100, 1, "claude"),
		ent(110, 100, "claude"),
		ent(120, 110, "node"),
	)
	use := usage(map[int32]float64{100: 1, 110: 4, 120: 20})
	res := sample(newEngine(&fakeAgent{}, nil, Options{}), tbl, use)
	if res.List.Total != 1 || len(res.List.Items) != 1 {
		t.Fatalf("total = %d, items = %d, want 1, 1", res.List.Total, len(res.List.Items))
	}
	it := res.List.Items[0]
	if it.PID != 100 || it.ParentPID != 0 || it.Procs != 3 || it.CPUPct != 25 {
		t.Errorf("item = %+v", it)
	}
	if res.Owner[110] != 100 || res.Owner[120] != 100 {
		t.Errorf("owner = %v", res.Owner)
	}
}

func TestSubAgentAfterShellOrOtherKind(t *testing.T) {
	cases := map[string]struct {
		mid  string
		kind string
	}{
		"shell between": {"bash", "claude"},
		"other kind":    {"", "codex"},
	}
	for name, c := range cases {
		es := []proctree.Entry{ent(1, 0, "launchd"), ent(100, 1, "claude")}
		parent := int32(100)
		if c.mid != "" {
			es = append(es, ent(110, 100, c.mid))
			parent = 110
		}
		es = append(es, ent(200, parent, c.kind))
		agents := []AgentProfile{newKindAgent("claude", "claude"), newKindAgent("codex", "codex")}
		eng := NewAttributor(agents, nil, Options{UID: testUID})
		res := eng.Sample(context.Background(), table(es...), usage(map[int32]float64{100: 10, 200: 10}), false)
		if len(res.List.Items) != 2 {
			t.Errorf("%s: got %d items, want 2", name, len(res.List.Items))
			continue
		}
		for _, it := range res.List.Items {
			if it.PID == 200 && it.ParentPID != 100 {
				t.Errorf("%s: parent_pid = %d, want 100", name, it.ParentPID)
			}
		}
	}
}

func TestSameKindGenericNames(t *testing.T) {
	// Two generic kinds share one profile. Different kinds stay apart.
	g := NewGeneric(map[string]string{"aider": "aider", "amp": "amp"})
	tbl := table(ent(1, 0, "launchd"), ent(100, 1, "aider"), ent(110, 100, "amp"), ent(120, 100, "aider"))
	eng := NewAttributor([]AgentProfile{g}, nil, Options{UID: testUID})
	res := eng.Sample(context.Background(), tbl, usage(map[int32]float64{100: 10, 110: 10, 120: 10}), false)
	got := map[int32]int32{}
	for _, it := range res.List.Items {
		got[it.PID] = it.ParentPID
	}
	if len(got) != 2 || got[110] != 100 {
		t.Errorf("items = %v, want 100 and the amp sub-agent 110", got)
	}
}

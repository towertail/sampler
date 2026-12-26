// Package attrib finds the AI agent sessions in a process table and
// ties each process to the session that owns it. Profiles know the
// agents and the drivers (the stack that runs an agent).
package attrib

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

const (
	// DefaultMinCPU is the CPU limit (percent of one core) of an item.
	DefaultMinCPU = 5.0
	// DefaultMinRSS is the memory limit (bytes) of an item.
	DefaultMinRSS = 500_000_000
	// DefaultDetailTimeout is the longest run of one Detail call.
	DefaultDetailTimeout = 2 * time.Second
	// MaxIdleItems is the cap of idle.items.
	MaxIdleItems = 100

	defaultBudget = time.Second
	defaultTTL    = 60 * time.Second
)

// Proc is the view of one process that profiles get.
type Proc struct {
	proctree.Entry
	args func() []string
	cwd  func() string
}

// Args returns the argv. It reads the argv one time for each (pid, start).
// It is empty on error, and for names that no profile asks for.
func (p Proc) Args() []string {
	if p.args == nil {
		return nil
	}
	return p.args()
}

// Cmd returns the argv as one string.
func (p Proc) Cmd() string { return strings.Join(p.Args(), " ") }

// Cwd returns the working folder. It is set only for agent roots and is
// empty on error.
func (p Proc) Cwd() string {
	if p.cwd == nil {
		return ""
	}
	return p.cwd()
}

// Agent is one agent process with its session context. The JSON tags of
// Agent and Layer are the format of the cache file.
type Agent struct {
	Kind     string `json:"kind"`
	PID      int32  `json:"-"`
	StartMS  int64  `json:"-"`
	Headless bool   `json:"headless,omitempty"`
	// SessionID, Title, Status, Version and Model are the session context.
	SessionID string `json:"session_id,omitempty"`
	Title     string `json:"title,omitempty"`
	Status    string `json:"status,omitempty"`
	Version   string `json:"version,omitempty"`
	Model     string `json:"model,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	// Ref is a key that the profile owns, for example the transcript
	// path. It never goes on the wire.
	Ref string `json:"ref,omitempty"`
}

// Layer is one driver of the stack above an agent.
type Layer struct {
	Kind    string            `json:"kind"`
	PID     int32             `json:"pid"`
	StartMS int64             `json:"start_ms"`
	Ctx     map[string]string `json:"ctx,omitempty"`
}

// AgentProfile knows one kind of agent.
type AgentProfile interface {
	Kind() string
	// EnvKeys is the allow-list of env keys that the profile reads.
	EnvKeys() []string
	// Match tells whether p is the root process of an agent.
	Match(p Proc) bool
	// Session reads the cheap session context. It runs on each sample.
	Session(p Proc, env Env) Agent
	// Detail reads the costly session context. The engine caches the result.
	Detail(ctx context.Context, a Agent) Agent
}

// DriverProfile knows one kind of layer above an agent (terminal, SSH, CI...).
type DriverProfile interface {
	Kind() string
	// Rank orders the layers. The highest rank is the primary driver.
	Rank() int
	EnvKeys() []string
	// Match tells whether the ancestor p is a layer of this kind.
	Match(p Proc, env Env) (Layer, bool)
	Detail(ctx context.Context, l Layer) Layer
}

// ArgHinter is an optional interface of a profile. The engine reads the
// argv only for the process names that a profile lists.
type ArgHinter interface {
	ArgNames() []string
}

// Options sets the engine.
type Options struct {
	Env EnvReader
	// Args reads the argv of a process.
	Args func(pid int32) []string
	// Cwd reads the working folder of a process.
	Cwd func(pid int32) string
	// Repo returns the repo root of a folder, or "".
	Repo func(cwd string) string
	// UID is the euid of the sampler (-1 on Windows). Detail runs only
	// for processes of this user.
	UID int32
	// Async is true in stream and push mode: Detail runs in the background
	// and the result shows in a later sample.
	Async bool
	// Budget is the longest wait for Detail in one Sample call when Async
	// is false. Default 1 s.
	Budget time.Duration
	// TTL is the age at which a cached detail runs again. Default 60 s.
	TTL time.Duration
	// MinCPU and MinRSS are the item limits.
	MinCPU float64
	MinRSS int64
	Now    func() time.Time
}

type procKey struct {
	pid   int32
	start int64
}

type entry struct {
	agent  Agent
	layers []Layer
	at     time.Time
	busy   bool
}

// Attributor ties processes to agent sessions. Call Sample from one
// goroutine at a time.
type Attributor struct {
	agents  []AgentProfile
	drivers []DriverProfile
	opts    Options

	// keys is the union of all EnvKeys.
	keys       []string
	agentKeys  [][]string
	driverKeys [][]string
	// driverEnv is true when a driver profile reads env keys.
	driverEnv bool
	argNames  map[string]struct{}

	mu    sync.Mutex
	cache map[procKey]*entry
	args  map[procKey][]string
	wg    sync.WaitGroup
}

// NewAttributor returns an engine. It sets the defaults of o and builds
// the union of the env allow-lists of all profiles.
func NewAttributor(agents []AgentProfile, drivers []DriverProfile, o Options) *Attributor {
	if o.Budget <= 0 {
		o.Budget = defaultBudget
	}
	if o.TTL <= 0 {
		o.TTL = defaultTTL
	}
	if o.MinCPU <= 0 {
		o.MinCPU = DefaultMinCPU
	}
	if o.MinRSS <= 0 {
		o.MinRSS = DefaultMinRSS
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Env == nil {
		o.Env = noEnv{}
	}
	t := &Attributor{
		agents:   agents,
		drivers:  drivers,
		opts:     o,
		argNames: map[string]struct{}{},
		cache:    map[procKey]*entry{},
		args:     map[procKey][]string{},
	}
	for _, a := range agents {
		keys := a.EnvKeys()
		t.agentKeys = append(t.agentKeys, keys)
		t.keys = append(t.keys, keys...)
		t.addHints(a)
	}
	for _, d := range drivers {
		keys := d.EnvKeys()
		t.driverKeys = append(t.driverKeys, keys)
		t.driverEnv = t.driverEnv || len(keys) > 0
		t.keys = append(t.keys, keys...)
		t.addHints(d)
	}
	slices.Sort(t.keys)
	t.keys = slices.Compact(t.keys)
	return t
}

type noEnv struct{}

func (noEnv) Read(int32, []string) Env { return nil }

func (t *Attributor) addHints(p any) {
	if h, ok := p.(ArgHinter); ok {
		for _, n := range h.ArgNames() {
			t.argNames[normName(n)] = struct{}{}
		}
	}
}

// normName lowers a process name and drops a ".exe" suffix and a login dash.
func normName(n string) string {
	return strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(n), ".exe"), "-")
}

// Result is the outcome of one Sample call.
type Result struct {
	List schema.AgentList
	// Owner maps each owned pid to the pid of its nearest agent root.
	Owner map[int32]int32
}

// Mark sets AgentPID on the rows that an agent owns.
func (r Result) Mark(items []schema.ProcSample) {
	for i := range items {
		items[i].AgentPID = r.Owner[items[i].PID]
	}
}

// Sample finds the sessions in tbl and adds the usage use. noCwd removes
// cwd and repo from the items; the profiles still use the cwd on the host.
func (t *Attributor) Sample(ctx context.Context, tbl proctree.Table, use map[int32]proctree.Usage, noCwd bool) Result {
	s := t.scan(tbl, use)
	t.refresh(ctx, s)
	res := t.build(s, noCwd)
	t.prune(tbl)
	return res
}

// Describe returns the full item of the agent that owns pid, with fresh
// detail and no cache. The item is nil when no agent owns pid. The owner
// map is the same as in Result, and is set also when the item is nil: a
// process above an agent has owned descendants. use is the usage of the
// processes that the caller read, or nil.
func (t *Attributor) Describe(ctx context.Context, tbl proctree.Table, use map[int32]proctree.Usage, pid int32, startMS int64, noCwd bool) (*schema.AgentItem, map[int32]int32, error) {
	if _, err := tbl.Check(pid, startMS); err != nil {
		return nil, nil, err
	}
	s := t.scan(tbl, use)
	rp, ok := s.owner[pid]
	if !ok {
		return nil, s.owner, nil
	}
	r := s.roots[rp]
	t.detailNow(ctx, s, r)
	item := t.item(s, r, noCwd)
	return &item, s.owner, nil
}

// Wait waits for the background Detail calls.
func (t *Attributor) Wait() { t.wg.Wait() }

// prune drops the cache entries of processes that left the table.
func (t *Attributor) prune(tbl proctree.Table) {
	gone := func(k procKey) bool {
		e, ok := tbl.Get(k.pid)
		return !ok || e.StartMS != k.start
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for k := range t.cache {
		if gone(k) {
			delete(t.cache, k)
		}
	}
	for k := range t.args {
		if gone(k) {
			delete(t.args, k)
		}
	}
}

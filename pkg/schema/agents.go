package schema

import "encoding/json"

// AgentList is the AI session block of a sample. A session is one
// top-level agent with its sub-agents.
type AgentList struct {
	// Total is the number of top-level sessions. Total = Active + Idle.Count.
	Total  int         `json:"total"`
	Active int         `json:"active"`
	CPUPct float64     `json:"cpu_pct"`
	RSS    int64       `json:"rss"`
	Procs  int         `json:"procs"`
	Idle   AgentIdle   `json:"idle"`
	Items  []AgentItem `json:"items"`
}

// AgentIdle sums the sessions that are below the item limits.
type AgentIdle struct {
	Count  int             `json:"count"`
	CPUPct float64         `json:"cpu_pct"`
	RSS    int64           `json:"rss"`
	Items  []AgentIdleItem `json:"items,omitempty"`
}

// AgentIdleItem is the short row of an idle agent.
type AgentIdleItem struct {
	PID       int32         `json:"pid"`
	StartTS   string        `json:"start_ts"`
	Kind      string        `json:"kind"`
	Headless  bool          `json:"headless"`
	ParentPID int32         `json:"parent_pid,omitempty"`
	Session   *AgentSession `json:"session,omitempty"`
	// Driver is the kind of the primary driver.
	Driver string  `json:"driver,omitempty"`
	CPUPct float64 `json:"cpu_pct"`
	RSS    int64   `json:"rss"`
}

// AgentItem is one agent (top-level or sub-agent). CPUPct, RSS and Procs
// count only the processes that the agent owns.
type AgentItem struct {
	PID       int32         `json:"pid"`
	StartTS   string        `json:"start_ts"`
	Kind      string        `json:"kind"`
	Headless  bool          `json:"headless"`
	ParentPID int32         `json:"parent_pid,omitempty"`
	Session   *AgentSession `json:"session,omitempty"`
	Drivers   []AgentDriver `json:"drivers,omitempty"`
	Cwd       string        `json:"cwd,omitempty"`
	Repo      string        `json:"repo,omitempty"`
	CPUPct    float64       `json:"cpu_pct"`
	RSS       int64         `json:"rss"`
	Procs     int           `json:"procs"`
	Top       *AgentTop     `json:"top,omitempty"`
}

// AgentSession is the session context that the agent profile finds.
type AgentSession struct {
	ID      string `json:"id,omitempty"`
	Title   string `json:"title,omitempty"`
	Status  string `json:"status,omitempty"`
	Version string `json:"version,omitempty"`
	Model   string `json:"model,omitempty"`
}

// AgentDriver is one layer of the stack that runs the agent, outer to inner.
type AgentDriver struct {
	Kind    string            `json:"kind"`
	PID     int32             `json:"pid"`
	StartTS string            `json:"start_ts,omitempty"`
	Primary bool              `json:"primary,omitempty"`
	Ctx     map[string]string `json:"ctx,omitempty"`
}

// AgentTop is the owned process with the most CPU.
type AgentTop struct {
	PID    int32   `json:"pid"`
	Name   string  `json:"name"`
	CPUPct float64 `json:"cpu_pct"`
}

// AgentDetailVersion is the value of the v key of an AgentDetail.
const AgentDetailVersion = 1

// AgentDetail is the detail of one process and its agent. It is the
// stdout of `agents --pid` and the body of PUT /v1/agents/{job}/detail.
// Chain is the ancestors, outer to inner (the parent of PID is last).
// Tree is PID and all its descendants. Agent is the agent that owns PID.
// It is absent when no agent owns PID. On an error, chain and tree are
// empty and Error tells the cause.
type AgentDetail struct {
	V       int          `json:"v"`
	TS      string       `json:"ts"`
	PID     int32        `json:"pid"`
	StartTS string       `json:"start_ts"`
	Agent   *AgentItem   `json:"agent,omitempty"`
	Chain   []ProcSample `json:"chain"`
	Tree    []ProcSample `json:"tree"`
	Error   string       `json:"error,omitempty"`
}

// KillResult is the stdout of the kill subcommand. Termed got SIGTERM
// (Windows: taskkill with no /F). Killed got SIGKILL (Windows: taskkill
// /F). Gone ended before a signal.
type KillResult struct {
	PID     int32   `json:"pid"`
	StartTS string  `json:"start_ts,omitempty"`
	Termed  []int32 `json:"termed"`
	Killed  []int32 `json:"killed"`
	Gone    []int32 `json:"gone"`
	Error   string  `json:"error,omitempty"`
}

// MarshalJSON writes nil lists as [].
func (r KillResult) MarshalJSON() ([]byte, error) {
	type plain KillResult
	r.Termed = orEmpty(r.Termed)
	r.Killed = orEmpty(r.Killed)
	r.Gone = orEmpty(r.Gone)
	return json.Marshal(plain(r))
}

// MarshalJSON writes nil lists as [].
func (d AgentDetail) MarshalJSON() ([]byte, error) {
	type plain AgentDetail
	d.Chain = orEmpty(d.Chain)
	d.Tree = orEmpty(d.Tree)
	return json.Marshal(plain(d))
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

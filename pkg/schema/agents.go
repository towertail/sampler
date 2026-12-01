package schema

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

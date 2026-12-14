package schema

import "time"

const SchemaVersion = 1

const tsLayout = "2006-01-02T15:04:05.000Z"

type Sample struct {
	V      int           `json:"v"`
	TS     string        `json:"ts"`
	Host   HostInfo      `json:"host"`
	CPU    CPUInfo       `json:"cpu"`
	Mem    MemInfo       `json:"mem"`
	Swap   MemInfo       `json:"swap"`
	Disks  *[]DiskSample `json:"disks,omitempty"`
	DiskIO *DiskIOInfo   `json:"disk_io,omitempty"`
	Net    *NetInfo      `json:"net,omitempty"`
	Procs  *ProcList     `json:"procs,omitempty"`
	Ports  *PortList     `json:"ports,omitempty"`
	Health *HealthInfo   `json:"health,omitempty"`
	Agents *AgentList    `json:"agents,omitempty"`
	// Skipped lists each tier-2 collector that gave no fresh value.
	Skipped []SkippedCollector `json:"skipped,omitempty"`
	Errors  []string           `json:"errors"`
}

// SkippedCollector tells that a collector gave its last good value, or none.
type SkippedCollector struct {
	Collector string `json:"collector"`
	Reason    string `json:"reason"`
	// LastTS is the time of the last good value. Omitted when there is none.
	LastTS string `json:"last_ts,omitempty"`
}

const (
	// SkipTimeout: the run did not end in time.
	SkipTimeout = "timeout"
	// SkipBusy: an earlier run is still busy.
	SkipBusy = "busy"
)

// HealthInfo is a set of cheap host-level health signals. Each field
// is nil when the OS does not expose it (for example zombies and PSI
// on Windows, PSI on kernels without CONFIG_PSI).
type HealthInfo struct {
	Procs          int            `json:"procs"`
	Zombies        *int           `json:"zombies,omitempty"`
	ZombieParents  []ZombieParent `json:"zombie_parents,omitempty"`
	PidsUsed       *int64         `json:"pids_used,omitempty"`
	PidsMax        *int64         `json:"pids_max,omitempty"`
	FilesUsed      *int64         `json:"files_used,omitempty"`
	FilesMax       *int64         `json:"files_max,omitempty"`
	PSI            *PSIInfo       `json:"psi,omitempty"`
	MemPressure    *int           `json:"mem_pressure,omitempty"`
	MemPressurePct *int           `json:"mem_pressure_pct,omitempty"`
	Mounts         *MountInfo     `json:"mounts,omitempty"`
	Docker         *DockerInfo    `json:"docker,omitempty"`
	NFS            *NFSInfo       `json:"nfs,omitempty"`
	Crashes        *CrashInfo     `json:"crashes,omitempty"`
	Sampler        *SamplerInfo   `json:"sampler,omitempty"`
}

// MountInfo counts the mounts by class. Network mounts are counted by type.
type MountInfo struct {
	Local         int            `json:"local"`
	Network       int            `json:"network"`
	Virtual       int            `json:"virtual"`
	NetworkByType map[string]int `json:"network_by_type,omitempty"`
}

// DockerInfo is the Docker usage from the Engine API. The block exists only
// when the host has a Docker socket.
type DockerInfo struct {
	CollectedTS       string      `json:"collected_ts"`
	Volumes           int         `json:"volumes"`
	VolumesUnused     int         `json:"volumes_unused"`
	Images            int         `json:"images"`
	ImagesUnused      int         `json:"images_unused"`
	Containers        int         `json:"containers"`
	ContainersStopped int         `json:"containers_stopped"`
	BuildCache        int         `json:"build_cache"`
	Reclaimable       DockerBytes `json:"reclaimable"`
	// Error tells why the sampler could not read Docker. The counts are then 0.
	Error   string         `json:"error,omitempty"`
	Runtime *DockerRuntime `json:"runtime,omitempty"`
}

const (
	RuntimeOrbStack      = "orbstack"
	RuntimeDockerDesktop = "docker_desktop"
	RuntimeColima        = "colima"
	RuntimeOther         = "other"
)

const (
	RuntimeRunning = "running"
	RuntimeStopped = "stopped"
	RuntimeUnknown = "unknown"
)

// DockerRuntime is the program that runs the Docker engine and its state.
type DockerRuntime struct {
	// Name is one of the Runtime names above.
	Name string `json:"name"`
	// State is running, stopped or unknown.
	State string `json:"state"`
	// Socket has ~ in place of the home folder.
	Socket string `json:"socket,omitempty"`
	// Answers is true when the engine answers GET /_ping.
	Answers bool `json:"answers"`
}

// DockerBytes is the size in bytes that a clean-up of unused items frees.
type DockerBytes struct {
	Volumes    int64 `json:"volumes"`
	Images     int64 `json:"images"`
	Containers int64 `json:"containers"`
	BuildCache int64 `json:"build_cache"`
	Total      int64 `json:"total"`
}

// NFSSourceOrbStack is the source of the mounts with a device that starts
// with "OrbStack:". Other sources are the host name of the NFS server.
const NFSSourceOrbStack = "OrbStack"

// NFSInfo is the NFS mount activity for each source. Omitted when the host
// has no NFS mount, no event and no log reader.
type NFSInfo struct {
	// WindowS is the time that the rates cover, 0 to 600.
	WindowS int `json:"window_s"`
	// Log is false when no kernel log reader ran in the window. The resets
	// are then not counted.
	Log     bool        `json:"log"`
	Sources []NFSSource `json:"sources,omitempty"`
}

// NFSSource holds the hourly rates of one NFS server. Each rate is the sum
// of the last 10 full minutes times 6.
type NFSSource struct {
	Source            string `json:"source"`
	MountsPerH        int    `json:"mounts_per_h"`
	ResetsPerH        int    `json:"resets_per_h"`
	NotRespondingPerH int    `json:"not_responding_per_h,omitempty"`
}

// CrashInfo lists the kernel panic reports of the last 7 days.
type CrashInfo struct {
	Panics7d int `json:"panics_7d"`
	// Panics has 5 entries at most, newest first.
	Panics []PanicReport `json:"panics,omitempty"`
	// Error tells why the sampler could not read the reports.
	Error string `json:"error,omitempty"`
}

// PanicReport is one kernel panic.
type PanicReport struct {
	TS string `json:"ts"`
	// Message has 200 characters at most.
	Message   string `json:"message"`
	Kext      string `json:"kext,omitempty"`
	UptimeS   int64  `json:"uptime_s,omitempty"`
	OSVersion string `json:"os_version,omitempty"`
	Incident  string `json:"incident,omitempty"`
	// File is the base name of the report file.
	File string `json:"file,omitempty"`
}

// SamplerInfo is the health of the sampler itself.
type SamplerInfo struct {
	// SampleMs is the time that this sample took to build.
	SampleMs int64 `json:"sample_ms"`
	// Timeouts10m counts the collector timeouts in the last 10 minutes.
	Timeouts10m       int            `json:"timeouts_10m"`
	TimeoutCollectors []string       `json:"timeout_collectors,omitempty"`
	Collectors        []CollectorRun `json:"collectors,omitempty"`
}

// CollectorRun is the last run of one collector.
type CollectorRun struct {
	Name   string `json:"name"`
	Tier   int    `json:"tier"`
	TookMs int64  `json:"took_ms"`
	// Result is ok, timeout, busy, error or off.
	Result string `json:"result"`
	// LastTS is the time of the last good value. Omitted when there is none.
	LastTS string `json:"last_ts,omitempty"`
}

const (
	RunOK      = "ok"
	RunTimeout = SkipTimeout
	RunBusy    = SkipBusy
	RunError   = "error"
	RunOff     = "off"
)

// ZombieParent is a process that holds unreaped zombie children.
type ZombieParent struct {
	PID   int32  `json:"pid"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// PSIInfo is Linux pressure stall information, avg10 in percent.
type PSIInfo struct {
	CPUSome float64 `json:"cpu_some"`
	MemSome float64 `json:"mem_some"`
	MemFull float64 `json:"mem_full"`
	IOSome  float64 `json:"io_some"`
	IOFull  float64 `json:"io_full"`
}

// ProcList is the per-process top-N slice plus the meta the Mac app needs to
// know how to display it: whether the sampler ran as root (so "missing" rows
// are because the user doesn't have visibility), how many rows were asked
// for, and the total/visible counts on the host.
type ProcList struct {
	Root    bool `json:"root"`
	TopN    int  `json:"top_n"`
	Total   int  `json:"total"`
	Visible int  `json:"visible"`
	// Skipped is true when Total exceeded the scan limit and the
	// per-process scan did not run. Items is then empty.
	Skipped bool         `json:"skipped,omitempty"`
	Items   []ProcSample `json:"items"`
}

// ProcSample is one process. Fields that require elevated access are
// omitted when the sampler can't read them — zero-valued rather than
// emitting nonsense. CPUPct is 0-100 (aggregate across cores, matches
// top(1) behavior on the host). ReadBytes/WriteBytes are lifetime
// cumulative disk I/O byte counters; nil when the sampler couldn't
// read them (Linux: /proc/<pid>/io denied without CAP_SYS_PTRACE or
// process ownership; macOS: gopsutil does not implement per-proc I/O).
// Cwd is the working folder and Repo is the nearest parent folder (or
// the folder itself) that holds .git. Parent is the name of the ppid
// process. ReadBps/WriteBps are disk I/O rates over the CPU window; nil
// means no visibility, a pointer to 0 means no I/O. GPUPct is the GPU
// busy time in percent of wall time over the CPU window (macOS only);
// nil means no data.
type ProcSample struct {
	PID        int32    `json:"pid"`
	PPID       int32    `json:"ppid,omitempty"`
	Name       string   `json:"name"`
	Cmd        string   `json:"cmd,omitempty"`
	User       string   `json:"user,omitempty"`
	CPUPct     float64  `json:"cpu_pct"`
	RSS        int64    `json:"rss"`
	Threads    int32    `json:"threads,omitempty"`
	State      string   `json:"state,omitempty"`
	StartTS    string   `json:"start_ts,omitempty"`
	ReadBytes  *int64   `json:"read_bytes,omitempty"`
	WriteBytes *int64   `json:"write_bytes,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	Repo       string   `json:"repo,omitempty"`
	Parent     string   `json:"parent,omitempty"`
	ReadBps    *int64   `json:"read_bps,omitempty"`
	WriteBps   *int64   `json:"write_bps,omitempty"`
	GPUPct     *float64 `json:"gpu_pct,omitempty"`
	// AgentPID is the pid of the AI agent that owns the row. It is the row
	// pid for the agent root itself.
	AgentPID int32 `json:"agent_pid,omitempty"`
}

type HostInfo struct {
	Name      string `json:"name"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	Kernel    string `json:"kernel"`
	UptimeS   int64  `json:"uptime_s"`
	Sampler   string `json:"sampler"`
	MachineID string `json:"machine_id,omitempty"`
}

type CPUInfo struct {
	Pct      float64 `json:"pct"`
	Load1    float64 `json:"load_1"`
	Load5    float64 `json:"load_5"`
	Load15   float64 `json:"load_15"`
	Cores    int     `json:"cores"`
	UserMs   int64   `json:"user_ms,omitempty"`
	SystemMs int64   `json:"system_ms,omitempty"`
	IdleMs   int64   `json:"idle_ms,omitempty"`
	IowaitMs int64   `json:"iowait_ms,omitempty"`
	IrqMs    int64   `json:"irq_ms,omitempty"`
	NiceMs   int64   `json:"nice_ms,omitempty"`
	StealMs  int64   `json:"steal_ms,omitempty"`
	TotalMs  int64   `json:"total_ms,omitempty"`
}

type MemInfo struct {
	Used  int64 `json:"used"`
	Total int64 `json:"total"`
}

type DiskSample struct {
	Mount string `json:"mount"`
	Fs    string `json:"fs"`
	Used  int64  `json:"used"`
	Total int64  `json:"total"`
	// Inode counts. Omitted when the filesystem reports none (btrfs, NTFS).
	InodesUsed  int64 `json:"inodes_used,omitempty"`
	InodesTotal int64 `json:"inodes_total,omitempty"`
	// Volumes holds the other mount points of the same APFS container.
	Volumes []string `json:"volumes,omitempty"`
}

type NetInfo struct {
	RxBps int64 `json:"rx_bps"`
	TxBps int64 `json:"tx_bps"`
	RxCum int64 `json:"rx_cum"`
	TxCum int64 `json:"tx_cum"`
}

// DiskIOInfo is system-wide disk I/O. Top-level fields are the aggregate
// sum across physical devices (partitions rolled up into their parent);
// `Devices` carries the same numbers broken out per physical device so
// the Mac app can chart a specific disk. The Mac app recomputes rates
// from cumulative counter deltas across polls (same pattern as NetInfo).
// ReadBps/WriteBps are populated from a short in-sampler delta window
// so one-shot mode produces usable numbers without prior state; zero in
// streaming mode until the second tick.
type DiskIOInfo struct {
	ReadBps  int64              `json:"read_bps"`
	WriteBps int64              `json:"write_bps"`
	ReadCum  int64              `json:"read_cum"`
	WriteCum int64              `json:"write_cum"`
	Devices  []DiskIODeviceInfo `json:"devices,omitempty"`
}

// DiskIODeviceInfo is per-block-device I/O counters. Name is the kernel
// device name (e.g. "nvme0n1", "sda") — partitions are excluded to
// avoid double-counting their parent device.
type DiskIODeviceInfo struct {
	Name     string `json:"name"`
	ReadBps  int64  `json:"read_bps"`
	WriteBps int64  `json:"write_bps"`
	ReadCum  int64  `json:"read_cum"`
	WriteCum int64  `json:"write_cum"`
}

// PortList is a per-PID aggregate view of open sockets on the host.
// Refreshed on a slower cadence than the rest of the sample (default 10s)
// because enumerating connections walks /proc/<pid>/fd/* on Linux which
// is the most expensive collector by an order of magnitude. Between
// refreshes the cached snapshot is re-emitted unchanged.
//
// CollectedTS is the wall-clock when the snapshot was actually built —
// distinct from the sample's top-level TS so the client can render
// "ports as of HH:MM:SS" instead of pretending the data is fresh.
//
// MaxConn is the cap passed to gopsutil's ConnectionsMax. Truncated is
// true when the cap was hit (some connections are not represented).
// Total is the number of connections observed (≤ MaxConn).
type PortList struct {
	Root        bool       `json:"root"`
	CollectedTS string     `json:"collected_ts"`
	MaxConn     int        `json:"max_conn"`
	Truncated   bool       `json:"truncated"`
	Total       int        `json:"total"`
	Items       []PortItem `json:"items"`
}

// PortItem is one process's port footprint. ListenTCP/ListenUDP are
// sorted, deduped local listening port numbers. EstOut is the count of
// outbound ESTABLISHED TCP connections; EstIn is the count of inbound
// ESTABLISHED TCP connections (peer connecting to one of our listening
// ports). UDPSockets counts UDP sockets without a peer (UDP has no
// connection state — this is "open udp ports"). TopRemotePorts are the
// most-frequently-seen remote ports for outbound connections (truncated
// to 5 entries) so the UI can spot "talking to a lot of :443" patterns.
type PortItem struct {
	PID            int32       `json:"pid"`
	Name           string      `json:"name,omitempty"`
	User           string      `json:"user,omitempty"`
	ListenTCP      []uint32    `json:"listen_tcp,omitempty"`
	ListenUDP      []uint32    `json:"listen_udp,omitempty"`
	EstOut         int         `json:"est_out"`
	EstIn          int         `json:"est_in"`
	UDPSockets     int         `json:"udp_sockets,omitempty"`
	TopRemotePorts []PortCount `json:"top_remote_ports,omitempty"`
}

// PortCount is a remote port + how many established outbound connections
// from this process target it.
type PortCount struct {
	Port  uint32 `json:"port"`
	Count int    `json:"count"`
}

func FormatTS(t time.Time) string {
	return t.UTC().Format(tsLayout)
}

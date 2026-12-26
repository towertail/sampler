// Package proctree reads the process table of the host in one pass and
// answers tree queries on it.
package proctree

import (
	"errors"
	"slices"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

var (
	// ErrGone means that no process has the pid.
	ErrGone = errors.New("process is gone")
	// ErrReused means that the pid now belongs to a newer process.
	ErrReused = errors.New("pid belongs to another process")
)

// Entry is one row of the process table.
type Entry struct {
	PID, PPID int32
	// Name is the kernel name. It is cut to 15 or 16 bytes on darwin and Linux.
	Name string
	// StartMS is ms since the epoch, as gopsutil CreateTime.
	StartMS int64
	// UID is -1 when unknown (Windows).
	UID int32
	// TTY is "" when the process has no terminal, else the name that ps
	// shows, for example ttys004 or pts/3.
	TTY string
	// Zombie is always false on Windows.
	Zombie bool
}

// Usage is the usage of one process from the CPU window.
type Usage struct {
	// Name is the full name from the scan.
	Name   string
	CPUPct float64
	RSS    int64
}

// Table is a snapshot of all processes with a parent index.
type Table struct {
	byPID map[int32]Entry
	kids  map[int32][]int32
	all   []Entry
}

// Read reads all processes in one pass. A process that ends during the
// read is skipped.
func Read() (Table, error) {
	list, err := readTable()
	if err != nil {
		return Table{}, err
	}
	return NewTable(list), nil
}

// NewTable builds the indexes of a list of entries.
func NewTable(entries []Entry) Table {
	t := Table{
		byPID: make(map[int32]Entry, len(entries)),
		kids:  make(map[int32][]int32, len(entries)/2),
		all:   slices.Clone(entries),
	}
	slices.SortFunc(t.all, func(a, b Entry) int { return int(a.PID) - int(b.PID) })
	for _, e := range t.all {
		t.byPID[e.PID] = e
		if e.PPID != e.PID {
			t.kids[e.PPID] = append(t.kids[e.PPID], e.PID)
		}
	}
	return t
}

// Get returns the entry of a pid.
func (t Table) Get(pid int32) (Entry, bool) {
	e, ok := t.byPID[pid]
	return e, ok
}

// Len returns the number of processes.
func (t Table) Len() int { return len(t.byPID) }

// All returns the entries in pid order. The caller must not change it.
func (t Table) All() []Entry { return t.all }

// Children returns the pids of the direct children of pid.
func (t Table) Children(pid int32) []int32 { return t.kids[pid] }

// Ancestors returns the parent first, up to and with pid 1 (or 0 on
// Windows). It stops on a loop or on a missing parent.
func (t Table) Ancestors(pid int32) []Entry {
	e, ok := t.byPID[pid]
	if !ok {
		return nil
	}
	var out []Entry
	for {
		next := e.PPID
		if next == pid || slices.ContainsFunc(out, func(a Entry) bool { return a.PID == next }) {
			return out
		}
		e, ok = t.byPID[next]
		if !ok {
			return out
		}
		out = append(out, e)
		if next == 1 {
			return out
		}
	}
}

// Subtree returns pid and all its descendants, deepest first. It stops
// on a loop.
func (t Table) Subtree(pid int32) []Entry {
	root, ok := t.byPID[pid]
	if !ok {
		return nil
	}
	seen := map[int32]bool{pid: true}
	out := []Entry{root}
	for i := 0; i < len(out); i++ {
		for _, c := range t.kids[out[i].PID] {
			if seen[c] {
				continue
			}
			seen[c] = true
			out = append(out, t.byPID[c])
		}
	}
	slices.Reverse(out)
	return out
}

// Check finds pid and compares the start time. A startMS of 0 skips the
// compare.
func (t Table) Check(pid int32, startMS int64) (Entry, error) {
	e, ok := t.byPID[pid]
	if !ok {
		return Entry{}, ErrGone
	}
	if startMS != 0 && e.StartMS != startMS {
		return Entry{}, ErrReused
	}
	return e, nil
}

// FormatStart converts StartMS to the wire start_ts.
func FormatStart(ms int64) string {
	return schema.FormatTS(time.UnixMilli(ms))
}

// ParseStart converts the wire start_ts to StartMS.
func ParseStart(ts string) (int64, error) {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return 0, err
	}
	return t.UnixMilli(), nil
}

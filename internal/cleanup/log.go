package cleanup

import (
	"encoding/json"
	"os"
	"sync"
)

// logMax is the size at which the log keeps one old file.
const logMax = 10 << 20

// Events of a LogEntry.
const (
	EventRefused  = "refused"
	EventAccepted = "accepted"
	EventItem     = "item"
	EventDone     = "done"
)

// LogEntry is one line of cleanup.log.
type LogEntry struct {
	TS        string   `json:"ts"`
	OrderID   string   `json:"order_id"`
	Event     string   `json:"event"`
	Code      string   `json:"code,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	ItemID    string   `json:"item_id,omitempty"`
	Action    string   `json:"action,omitempty"`
	Path      string   `json:"path,omitempty"`
	State     string   `json:"state,omitempty"`
	Bytes     int64    `json:"bytes,omitempty"`
	Approvers []string `json:"approvers,omitempty"`
	// PID and Tree are the target of a stop.
	PID  int32 `json:"pid,omitempty"`
	Tree bool  `json:"tree,omitempty"`
}

// Log is cleanup.log, with the orders and the stops: JSON lines, mode 0600, append only. At 10 MB it
// keeps one old file (cleanup.log.1).
type Log struct {
	mu   sync.Mutex
	path string
}

// OpenLog makes the log file when it is not there.
func OpenLog(path string) (*Log, error) {
	l := &Log{path: path}
	f, err := l.open()
	if err != nil {
		return nil, err
	}
	return l, f.Close()
}

func (l *Log) open() (*os.File, error) {
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|noFollow, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Write adds one line.
func (l *Log) Write(e LogEntry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if fi, err := os.Lstat(l.path); err == nil && fi.Size()+int64(len(b)) > logMax {
		if err := os.Rename(l.path, l.path+".1"); err != nil {
			return err
		}
	}
	f, err := l.open()
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Path returns the file of the log.
func (l *Log) Path() string { return l.path }

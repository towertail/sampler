package proctree

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// nodev is the tdev value of a process with no terminal.
const nodev = -1

// sZomb is p_stat for a zombie in <sys/proc.h>.
const sZomb = 5

func readTable() ([]Entry, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(procs))
	for i := range procs {
		p := &procs[i]
		out = append(out, Entry{
			PID:     p.Proc.P_pid,
			PPID:    p.Eproc.Ppid,
			Name:    unix.ByteSliceToString(p.Proc.P_comm[:]),
			StartMS: p.Proc.P_starttime.Sec*1000 + int64(p.Proc.P_starttime.Usec)/1000,
			UID:     int32(p.Eproc.Ucred.Uid),
			TTY:     ttyName(p.Eproc.Tdev),
			Zombie:  p.Proc.P_stat == sZomb,
		})
	}
	return out, nil
}

// ttyRescan is the shortest time between two scans of /dev.
const ttyRescan = 10 * time.Second

var ttys struct {
	mu   sync.Mutex
	at   time.Time
	devs map[int32]string
}

// ttyName maps a device number to a name. It scans /dev/tty* when a
// device is new, at most once each ttyRescan.
func ttyName(dev int32) string {
	if dev == nodev {
		return ""
	}
	ttys.mu.Lock()
	defer ttys.mu.Unlock()
	if name, ok := ttys.devs[dev]; ok {
		return name
	}
	if ttys.devs != nil && time.Since(ttys.at) < ttyRescan {
		return ""
	}
	ttys.devs = map[int32]string{}
	ttys.at = time.Now()
	names, _ := filepath.Glob("/dev/tty*")
	for _, n := range names {
		fi, err := os.Stat(n)
		if err != nil {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			ttys.devs[st.Rdev] = filepath.Base(n)
		}
	}
	return ttys.devs[dev]
}

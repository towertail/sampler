package proctree

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/shirou/gopsutil/v4/host"
)

// clockTicks is CLK_TCK. It is 100 on all Linux targets that we build.
// gopsutil uses the same default.
const clockTicks = 100

func readTable() ([]Entry, error) {
	dir, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	boot, _ := host.BootTime()
	out := make([]Entry, 0, len(dir))
	buf := make([]byte, 1024)
	for _, d := range dir {
		pid, err := strconv.ParseInt(d.Name(), 10, 32)
		if err != nil {
			continue
		}
		path := "/proc/" + d.Name()
		f, err := os.Open(path + "/stat")
		if err != nil {
			continue
		}
		n, _ := f.Read(buf)
		f.Close()
		e, ok := parseProcStat(buf[:n], int64(boot))
		if !ok {
			continue
		}
		e.PID = int32(pid)
		e.UID = -1
		if fi, err := os.Stat(path); err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				e.UID = int32(st.Uid)
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// parseProcStat parses "pid (comm) S ppid ...". The comm can hold spaces
// and parens, so the split is on the last ')'. PID and UID stay unset.
func parseProcStat(b []byte, bootSec int64) (Entry, bool) {
	open := bytes.IndexByte(b, '(')
	end := bytes.LastIndexByte(b, ')')
	if open < 0 || end < open || end+2 >= len(b) {
		return Entry{}, false
	}
	// rest[0] is field 3 (state), so field n is rest[n-3].
	rest := strings.Fields(string(b[end+2:]))
	if len(rest) < 20 {
		return Entry{}, false
	}
	ppid, err := strconv.ParseInt(rest[1], 10, 32)
	if err != nil {
		return Entry{}, false
	}
	ttyNr, err := strconv.ParseUint(rest[4], 10, 64)
	if err != nil {
		return Entry{}, false
	}
	ticks, err := strconv.ParseUint(rest[19], 10, 64)
	if err != nil {
		return Entry{}, false
	}
	return Entry{
		PPID:    int32(ppid),
		Name:    string(b[open+1 : end]),
		StartMS: bootSec*1000 + int64(ticks*1000/clockTicks),
		TTY:     ttyName(ttyNr),
		Zombie:  rest[0] == "Z",
	}, true
}

// ttyName names a tty_nr value. Major 136 to 143 is pts, major 4 is tty.
// Other majors give "".
func ttyName(nr uint64) string {
	if nr == 0 {
		return ""
	}
	major := (nr >> 8) & 0xfff
	minor := (nr & 0xff) | ((nr >> 12) & 0xfff00)
	switch {
	case major >= 136 && major <= 143:
		return fmt.Sprintf("pts/%d", minor)
	case major == 4:
		return fmt.Sprintf("tty%d", minor)
	}
	return ""
}

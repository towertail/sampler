//go:build !darwin && !linux && !windows

package proctree

import "github.com/shirou/gopsutil/v4/process"

func readTable() ([]Entry, error) {
	procs, err := process.Processes()
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(procs))
	for _, p := range procs {
		ppid, err := p.Ppid()
		if err != nil {
			continue
		}
		name, _ := p.Name()
		start, _ := p.CreateTime()
		out = append(out, Entry{PID: p.Pid, PPID: ppid, Name: name, StartMS: start, UID: -1})
	}
	return out, nil
}

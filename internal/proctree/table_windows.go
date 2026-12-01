package proctree

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func readTable() ([]Entry, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	pe := windows.ProcessEntry32{}
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil, err
	}
	var out []Entry
	for {
		out = append(out, Entry{
			PID:     int32(pe.ProcessID),
			PPID:    int32(pe.ParentProcessID),
			Name:    windows.UTF16ToString(pe.ExeFile[:]),
			StartMS: startMS(pe.ProcessID),
			UID:     -1,
		})
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return out, nil
}

// startMS returns the creation time of a process, as gopsutil CreateTime.
// It returns 0 when the process denies access.
func startMS(pid uint32) int64 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0
	}
	return creation.Nanoseconds() / 1e6
}

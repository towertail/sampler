package attrib

import "io/fs"

// Sys holds the host access of the profiles.
type Sys struct {
	// Home is rooted at the home folder of the sampler user.
	Home fs.FS
	// Root is rooted at the file system root, for proc/<pid>/cgroup.
	Root fs.FS
	Run  Runner
}

// DefaultProfiles returns all profiles in match order.
func DefaultProfiles(sys Sys) ([]AgentProfile, []DriverProfile) {
	agents := []AgentProfile{
		NewClaude(sys.Home),
		NewCodex(sys.Home),
		NewOpenCode(sys.Home),
		NewGemini(sys.Home),
		NewGeneric(nil),
	}
	drivers := []DriverProfile{
		NewCI(),
		NewOrca(sys.Run),
		NewConductor(),
		NewTrebi(),
		NewJobi(),
		NewIDE(),
		NewSSH(),
		NewService(sys.Root),
		NewTmux(sys.Run),
		NewScheduler(),
		NewShell(),
		NewTerminalApp(),
		NewDetached(),
	}
	return agents, drivers
}

// noHome is the home folder of a host with no home access. It is empty.
type noHome struct{}

func (noHome) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }

// orNoHome returns home, or an empty folder when home is nil.
func orNoHome(home fs.FS) fs.FS {
	if home == nil {
		return noHome{}
	}
	return home
}

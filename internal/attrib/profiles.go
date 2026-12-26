package attrib

import (
	"context"
	"io/fs"
	"path"
	"slices"
	"time"
)

// maxCandidates caps the session files that one Detail call opens.
const maxCandidates = 8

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

// newestSince returns the paths of the files in dirs that keep accepts
// and that changed at or after startMS, newest first.
func newestSince(ctx context.Context, home fs.FS, dirs []string, startMS int64, keep func(name string) bool) []string {
	type candidate struct {
		path  string
		mtime time.Time
	}
	start := time.UnixMilli(startMS)
	var found []candidate
	for _, dir := range dirs {
		if ctx.Err() != nil {
			return nil
		}
		ents, err := fs.ReadDir(home, dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.IsDir() || !keep(e.Name()) {
				continue
			}
			if info, err := e.Info(); err == nil && !info.ModTime().Before(start) {
				found = append(found, candidate{path.Join(dir, e.Name()), info.ModTime()})
			}
		}
	}
	slices.SortFunc(found, func(x, y candidate) int { return y.mtime.Compare(x.mtime) })
	var out []string
	for _, c := range found[:min(len(found), maxCandidates)] {
		out = append(out, c.path)
	}
	return out
}

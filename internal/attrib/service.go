package attrib

import (
	"context"
	"io/fs"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

var (
	containerID = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// idPrefixes are the prefixes of a cgroup name that holds a container id.
	idPrefixes = []string{"docker-", "libpod-", "cri-containerd-", "crio-"}
)

const cgroupMax = 16 << 10

// Service is the driver for a container or a systemd service (rank 50).
// It works on Linux only. The cgroup paths were not checked on a live
// Linux host. The tests use recorded lines.
type Service struct {
	root fs.FS
	goos string
}

// NewService returns the driver. root is the file system root, for
// proc/<pid>/cgroup.
func NewService(root fs.FS) *Service { return &Service{root: root, goos: runtime.GOOS} }

func (s *Service) Kind() string      { return "service" }
func (s *Service) Rank() int         { return 50 }
func (s *Service) EnvKeys() []string { return nil }

// Match reads the cgroup of the ancestor. A container id gives kind
// container, a container runtime name gives kind container, and a
// .service name gives kind systemd.
func (s *Service) Match(p Proc, _ Env) (Layer, bool) {
	if s.goos != "linux" || s.root == nil {
		return Layer{}, false
	}
	paths := s.cgroupPaths(p.PID)
	for _, cp := range paths {
		if id := containerFromPath(cp); id != "" {
			return Layer{Kind: "container", Ctx: map[string]string{"container_id": id}}, true
		}
	}
	if n := normName(p.Name); strings.HasPrefix(n, "containerd-shim") || n == "conmon" || n == "runc" {
		return Layer{Kind: "container"}, true
	}
	for _, cp := range paths {
		if u := unitFromPath(cp); u != "" {
			return Layer{Kind: "systemd", Ctx: map[string]string{"unit": u}}, true
		}
	}
	return Layer{}, false
}

func (s *Service) Detail(_ context.Context, l Layer) Layer { return l }

// cgroupPaths returns the paths of /proc/<pid>/cgroup. The v2 line
// ("0::") comes first.
func (s *Service) cgroupPaths(pid int32) []string {
	f, err := s.root.Open("proc/" + strconv.Itoa(int(pid)) + "/cgroup")
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, cgroupMax)
	n, _ := f.Read(buf)
	var v2, v1 []string
	for _, line := range strings.Split(string(buf[:n]), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		if parts[0] == "0" {
			v2 = append(v2, parts[2])
		} else {
			v1 = append(v1, parts[2])
		}
	}
	return append(v2, v1...)
}

func containerFromPath(p string) string {
	for _, el := range strings.Split(p, "/") {
		el = strings.TrimSuffix(el, ".scope")
		for _, pre := range idPrefixes {
			el = strings.TrimPrefix(el, pre)
		}
		if containerID.MatchString(el) {
			return el
		}
	}
	return ""
}

// unitFromPath returns the last .service element. It skips the user
// manager (user@1000.service), which holds all user processes.
func unitFromPath(p string) string {
	els := strings.Split(p, "/")
	for i := len(els) - 1; i >= 0; i-- {
		if strings.HasSuffix(els[i], ".service") && !strings.HasPrefix(els[i], "user@") {
			return els[i]
		}
	}
	return ""
}

package attrib

import (
	"strings"
	"testing"
	"testing/fstest"
)

const dockerID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func serviceMatch(goos, cgroup, name string) (Layer, bool) {
	root := fstest.MapFS{"proc/7/cgroup": &fstest.MapFile{Data: []byte(cgroup)}}
	s := NewService(root)
	s.goos = goos
	p := testProc(7, 1000, name, "/")
	return s.Match(p, nil)
}

func TestServiceCgroup(t *testing.T) {
	l, ok := serviceMatch("linux", "0::/system.slice/docker-"+dockerID+".scope\n", "node")
	if !ok || l.Kind != "container" || l.Ctx["container_id"] != dockerID {
		t.Errorf("v2 docker: %+v, %v", l, ok)
	}
	l, ok = serviceMatch("linux", "12:cpu,cpuacct:/docker/"+dockerID+"\n1:name=systemd:/docker/"+dockerID+"\n", "node")
	if !ok || l.Kind != "container" || l.Ctx["container_id"] != dockerID {
		t.Errorf("v1 docker: %+v, %v", l, ok)
	}
	l, ok = serviceMatch("linux", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/job.service\n", "node")
	if !ok || l.Kind != "systemd" || l.Ctx["unit"] != "job.service" {
		t.Errorf("service: %+v, %v", l, ok)
	}
}

func TestServiceCgroupNoMatch(t *testing.T) {
	for name, cg := range map[string]string{
		"session scope": "0::/user.slice/user-1000.slice/session-3.scope\n",
		"user manager":  "0::/user.slice/user-1000.slice/user@1000.service\n",
		"short id":      "0::/system.slice/docker-abc.scope\n",
		"empty":         "",
		"bad line":      "garbage\n",
	} {
		if l, ok := serviceMatch("linux", cg, "bash"); ok {
			t.Errorf("%s: matched %+v", name, l)
		}
	}
}

func TestServiceRuntimeName(t *testing.T) {
	for _, n := range []string{"containerd-shim", "containerd-shim-runc-v2", "conmon", "runc"} {
		l, ok := serviceMatch("linux", "0::/system.slice/containerd.service\n", n)
		if !ok || l.Kind != "container" {
			t.Errorf("%s: %+v, %v", n, l, ok)
		}
	}
}

func TestServiceOnlyLinux(t *testing.T) {
	if _, ok := serviceMatch("darwin", "0::/system.slice/docker-"+dockerID+".scope\n", "conmon"); ok {
		t.Error("matched on darwin")
	}
	if _, ok := NewService(nil).Match(testProc(7, 1, "conmon", "/"), nil); ok {
		t.Error("matched with no root")
	}
}

func TestServiceBigCgroupFile(t *testing.T) {
	big := strings.Repeat("x", cgroupMax*2)
	if _, ok := serviceMatch("linux", big, "bash"); ok {
		t.Error("matched garbage")
	}
}

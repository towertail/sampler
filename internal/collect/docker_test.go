package collect

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// serveDocker serves h on a unix socket. The path stays short because
// macOS limits a socket path to 104 bytes.
func serveDocker(t *testing.T, h http.Handler) *Docker {
	t.Helper()
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	return newDocker(sock, "", schema.RuntimeOther, nil)
}

func TestDockerInfoFromSystemDF(t *testing.T) {
	body, err := os.ReadFile("testdata/docker-system-df.json")
	if err != nil {
		t.Fatal(err)
	}
	d := serveDocker(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/system/df" {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	got, err := d.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := schema.DockerInfo{
		Volumes: 4, VolumesUnused: 3,
		Images: 3, ImagesUnused: 2,
		Containers: 3, ContainersStopped: 2,
		BuildCache: 3,
		Reclaimable: schema.DockerBytes{
			Volumes: 307, Images: 150, Containers: 20, BuildCache: 60, Total: 537,
		},
	}
	if _, err := time.Parse(time.RFC3339, got.CollectedTS); err != nil {
		t.Errorf("collected_ts = %q: %v", got.CollectedTS, err)
	}
	got.CollectedTS = ""
	if got != want {
		t.Errorf("info = %+v\nwant   %+v", got, want)
	}
}

func TestDockerInfoHTTPError(t *testing.T) {
	d := serveDocker(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	if _, err := d.Info(context.Background()); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("err = %v, want status 500", err)
	}
	info, errs := d.Collect(context.Background())
	if info.Error == "" || info.CollectedTS == "" || len(errs) != 0 {
		t.Errorf("collect = %+v, %v; want Error and collected_ts set", info, errs)
	}
}

func TestDockerInfoBadJSON(t *testing.T) {
	d := serveDocker(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("{"))
	}))
	if _, err := d.Info(context.Background()); err == nil {
		t.Error("want a decode error")
	}
}

func TestDockerInfoNoDaemon(t *testing.T) {
	d := newDocker(filepath.Join(t.TempDir(), "none.sock"), "", schema.RuntimeOther, nil)
	if _, err := d.Info(context.Background()); err == nil {
		t.Error("want a dial error")
	}
}

type fakeInfo struct{ mode fs.FileMode }

func (fakeInfo) Name() string        { return "" }
func (fakeInfo) Size() int64         { return 0 }
func (f fakeInfo) Mode() fs.FileMode { return f.mode }
func (fakeInfo) ModTime() time.Time  { return time.Time{} }
func (fakeInfo) IsDir() bool         { return false }
func (fakeInfo) Sys() any            { return nil }

// statSet reports the given paths as sockets.
func statSet(paths ...string) func(string) (fs.FileInfo, error) {
	return func(p string) (fs.FileInfo, error) {
		for _, q := range paths {
			if p == q {
				return fakeInfo{fs.ModeSocket}, nil
			}
		}
		return nil, fs.ErrNotExist
	}
}

func TestFindDockerOrder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Docker socket on Windows")
	}
	home := "/home/u"
	all := []string{
		"/run/custom.sock",
		home + "/.orbstack/run/docker.sock",
		home + "/.docker/run/docker.sock",
		home + "/.colima/default/docker.sock",
		"/var/run/docker.sock",
	}
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	tests := []struct {
		name string
		env  map[string]string
		have []string
		want string
	}{
		{"DOCKER_HOST first", map[string]string{"DOCKER_HOST": "unix:///run/custom.sock"}, all, "/run/custom.sock"},
		{"tcp host is ignored", map[string]string{"DOCKER_HOST": "tcp://1.2.3.4:2375"}, all, home + "/.orbstack/run/docker.sock"},
		{"orbstack", nil, all, home + "/.orbstack/run/docker.sock"},
		{"docker desktop", nil, all[2:], home + "/.docker/run/docker.sock"},
		{"colima", nil, all[3:], home + "/.colima/default/docker.sock"},
		{"system", nil, all[4:], "/var/run/docker.sock"},
		{"missing DOCKER_HOST path falls through", map[string]string{"DOCKER_HOST": "unix:///run/none.sock"}, all[4:], "/var/run/docker.sock"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, ok := FindDocker(env(tt.env), home, statSet(tt.have...))
			if !ok || d.socket != tt.want {
				t.Errorf("socket = %v (%v), want %s", d, ok, tt.want)
			}
		})
	}
}

func TestFindDockerNone(t *testing.T) {
	if d, ok := FindDocker(func(string) string { return "" }, "/home/u", statSet()); ok || d != nil {
		t.Errorf("got %v, %v; want none", d, ok)
	}
}

func TestFindDockerSkipsRegularFile(t *testing.T) {
	stat := func(string) (fs.FileInfo, error) { return fakeInfo{0o644}, nil }
	if _, ok := FindDocker(func(string) string { return "" }, "/home/u", stat); ok {
		t.Error("a regular file is not a socket")
	}
}

func TestRuntimeOf(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Docker socket on Windows")
	}
	home := "/home/u"
	tests := map[string]string{
		home + "/.orbstack/run/docker.sock":   schema.RuntimeOrbStack,
		home + "/.docker/run/docker.sock":     schema.RuntimeDockerDesktop,
		home + "/.colima/default/docker.sock": schema.RuntimeColima,
		"/var/run/docker.sock":                schema.RuntimeOther,
		"/run/custom.sock":                    schema.RuntimeOther,
		home + "/.orbstackx/run/docker.sock":  schema.RuntimeOther,
	}
	for sock, want := range tests {
		if got := runtimeOf(sock, home); got != want {
			t.Errorf("runtimeOf(%s) = %s, want %s", sock, got, want)
		}
	}
	if got := runtimeOf(home+"/.orbstack/run/docker.sock", ""); got != schema.RuntimeOther {
		t.Errorf("no home: %s", got)
	}
}

// shortSock returns a socket path that nothing listens on. The path stays
// short because macOS limits a socket path to 104 bytes.
func shortSock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "d.sock")
}

func failOrb(t *testing.T) orbStatus {
	return func(context.Context) (string, error) {
		t.Error("orb status ran")
		return "", nil
	}
}

func TestDockerRuntimePing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Docker socket on Windows")
	}
	d := serveDocker(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_ping" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("OK"))
	}))
	home := filepath.Dir(filepath.Dir(d.socket))
	d.home, d.runtime, d.orb = home, schema.RuntimeColima, failOrb(t)
	want := schema.DockerRuntime{
		Name: schema.RuntimeColima, State: schema.RuntimeRunning, Answers: true,
		Socket: "~/" + filepath.Join(filepath.Base(filepath.Dir(d.socket)), "d.sock"),
	}
	if got := d.Runtime(context.Background()); got != want {
		t.Errorf("runtime = %+v, want %+v", got, want)
	}
}

func TestDockerRuntimeOrbStopped(t *testing.T) {
	sock := shortSock(t)
	var calls int
	orb := func(context.Context) (string, error) { calls++; return "Stopped\n", nil }
	d := newDocker(sock, "/home/u", schema.RuntimeOrbStack, orb)
	rt := d.Runtime(context.Background())
	if rt.State != schema.RuntimeStopped || rt.Answers || rt.Name != schema.RuntimeOrbStack || calls != 1 {
		t.Errorf("runtime = %+v, calls = %d", rt, calls)
	}
	info, errs := d.Collect(context.Background())
	if info.Error == "" || len(errs) != 0 || info.Runtime == nil || info.Runtime.State != schema.RuntimeStopped {
		t.Errorf("collect = %+v, %v; want Error and Runtime", info, errs)
	}
}

func TestDockerRuntimeOrbUnknown(t *testing.T) {
	sock := shortSock(t)
	orb := func(context.Context) (string, error) { return "", errors.New("boom") }
	d := newDocker(sock, "/home/u", schema.RuntimeOrbStack, orb)
	if rt := d.Runtime(context.Background()); rt.State != schema.RuntimeUnknown {
		t.Errorf("state = %s, want unknown", rt.State)
	}
}

func TestDockerRuntimeNoSocketStopped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Docker socket on Windows")
	}
	d := newDocker(shortSock(t), "", schema.RuntimeOther, nil)
	if rt := d.Runtime(context.Background()); rt.State != schema.RuntimeStopped || rt.Answers {
		t.Errorf("runtime = %+v", rt)
	}
}

func TestDockerCollectKeepsRuntime(t *testing.T) {
	body, err := os.ReadFile("testdata/docker-system-df.json")
	if err != nil {
		t.Fatal(err)
	}
	d := serveDocker(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(body) }))
	d.runtime, d.orb = schema.RuntimeOrbStack, failOrb(t)
	info, _ := d.Collect(context.Background())
	if info.Runtime == nil || info.Runtime.State != schema.RuntimeRunning || !info.Runtime.Answers {
		t.Errorf("runtime = %+v", info.Runtime)
	}
}

type dirInfo struct{ fakeInfo }

func (dirInfo) IsDir() bool { return true }

// dirStat reports the given paths as folders and the others as missing.
func dirStat(dirs ...string) func(string) (fs.FileInfo, error) {
	return func(p string) (fs.FileInfo, error) {
		for _, q := range dirs {
			if p == q {
				return dirInfo{}, nil
			}
		}
		return nil, fs.ErrNotExist
	}
}

func TestFindDockerOrbStackStopped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Docker socket on Windows")
	}
	home := "/home/u"
	d, ok := FindDocker(func(string) string { return "" }, home, dirStat(home+"/.orbstack"))
	if !ok || d.socket != home+"/.orbstack/run/docker.sock" || d.runtime != schema.RuntimeOrbStack {
		t.Fatalf("got %+v, %v", d, ok)
	}
	if _, ok := FindDocker(func(string) string { return "" }, home, dirStat()); ok {
		t.Error("no ~/.orbstack: want none")
	}
}

func TestFindOrb(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Docker socket on Windows")
	}
	home := "/home/u"
	exec := func(paths ...string) func(string) (fs.FileInfo, error) {
		return func(p string) (fs.FileInfo, error) {
			for _, q := range paths {
				if p == q {
					return fakeInfo{0o755}, nil
				}
			}
			return nil, fs.ErrNotExist
		}
	}
	all := []string{
		home + "/.orbstack/bin/orb",
		"/opt/homebrew/bin/orb",
		"/usr/local/bin/orb",
		"/Applications/OrbStack.app/Contents/MacOS/bin/orb",
	}
	for i, want := range all {
		if got := findOrb(home, exec(all[i:]...)); got != want {
			t.Errorf("findOrb = %q, want %q", got, want)
		}
	}
	if got := findOrb(home, exec()); got != "" {
		t.Errorf("findOrb = %q, want none", got)
	}
	notExec := func(string) (fs.FileInfo, error) { return fakeInfo{0o644}, nil }
	if got := findOrb(home, notExec); got != "" {
		t.Errorf("a file without the execute bit gave %q", got)
	}
}

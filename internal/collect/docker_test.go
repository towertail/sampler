package collect

import (
	"context"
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
	return newDocker(sock)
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
	d := newDocker(filepath.Join(t.TempDir(), "none.sock"))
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

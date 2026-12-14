package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// Docker reads the usage of a Docker daemon over its unix socket.
type Docker struct {
	socket string
	// home is the home folder. It is empty when unknown.
	home string
	// runtime is one of the schema.Runtime names.
	runtime string
	// orb reads the state of OrbStack. It is nil when orb is not found.
	orb    orbStatus
	client *http.Client
}

// orbStatus returns the output of `orb status`.
type orbStatus func(ctx context.Context) (string, error)

// orbStatusLimit cancels one `orb status` run.
const orbStatusLimit = 5 * time.Second

// FindDocker looks for a Docker socket. The order is DOCKER_HOST (unix://
// only), OrbStack, Docker Desktop, Colima, then /var/run/docker.sock. It
// returns false when no socket exists, and always on Windows. When no socket
// exists but ~/.orbstack is a folder, OrbStack is installed and stopped: the
// result then has the OrbStack socket path.
func FindDocker(env func(string) string, home string, stat func(string) (fs.FileInfo, error)) (*Docker, bool) {
	if runtime.GOOS == "windows" {
		return nil, false
	}
	var paths []string
	if host, ok := strings.CutPrefix(env("DOCKER_HOST"), "unix://"); ok && host != "" {
		paths = append(paths, host)
	}
	if home != "" {
		paths = append(paths,
			filepath.Join(home, ".orbstack", "run", "docker.sock"),
			filepath.Join(home, ".docker", "run", "docker.sock"),
			filepath.Join(home, ".colima", "default", "docker.sock"),
		)
	}
	paths = append(paths, "/var/run/docker.sock")
	var orb orbStatus
	if path := findOrb(home, stat); path != "" {
		orb = execOrbStatus(path)
	}
	for _, p := range paths {
		if fi, err := stat(p); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			return newDocker(p, home, runtimeOf(p, home), orb), true
		}
	}
	if home != "" {
		if fi, err := stat(filepath.Join(home, ".orbstack")); err == nil && fi.IsDir() {
			sock := filepath.Join(home, ".orbstack", "run", "docker.sock")
			return newDocker(sock, home, schema.RuntimeOrbStack, orb), true
		}
	}
	return nil, false
}

// runtimeOf names the runtime that owns a socket path.
func runtimeOf(socket, home string) string {
	if home != "" {
		switch {
		case strings.HasPrefix(socket, filepath.Join(home, ".orbstack")+"/"):
			return schema.RuntimeOrbStack
		case strings.HasPrefix(socket, filepath.Join(home, ".docker")+"/"):
			return schema.RuntimeDockerDesktop
		case strings.HasPrefix(socket, filepath.Join(home, ".colima")+"/"):
			return schema.RuntimeColima
		}
	}
	return schema.RuntimeOther
}

// findOrb returns the path of the orb program, or "" when there is none.
func findOrb(home string, stat func(string) (fs.FileInfo, error)) string {
	var paths []string
	if home != "" {
		paths = append(paths, filepath.Join(home, ".orbstack", "bin", "orb"))
	}
	paths = append(paths,
		"/opt/homebrew/bin/orb",
		"/usr/local/bin/orb",
		"/Applications/OrbStack.app/Contents/MacOS/bin/orb",
	)
	for _, p := range paths {
		if fi, err := stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

func execOrbStatus(path string) orbStatus {
	return func(ctx context.Context) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, orbStatusLimit)
		defer cancel()
		out, err := exec.CommandContext(ctx, path, "status").Output()
		return strings.TrimSpace(string(out)), err
	}
}

func newDocker(socket, home, rt string, orb orbStatus) *Docker {
	var dialer net.Dialer
	return &Docker{
		socket:  socket,
		home:    home,
		runtime: rt,
		orb:     orb,
		client: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socket)
			},
			DisableKeepAlives: true,
		}},
	}
}

// systemDF is the part of GET /system/df that Info reads.
type systemDF struct {
	Images []struct {
		Containers int   `json:"Containers"`
		Size       int64 `json:"Size"`
	} `json:"Images"`
	Containers []struct {
		State  string `json:"State"`
		SizeRw int64  `json:"SizeRw"`
	} `json:"Containers"`
	Volumes []struct {
		UsageData *struct {
			RefCount int   `json:"RefCount"`
			Size     int64 `json:"Size"`
		} `json:"UsageData"`
	} `json:"Volumes"`
	BuildCache []struct {
		InUse  bool  `json:"InUse"`
		Shared bool  `json:"Shared"`
		Size   int64 `json:"Size"`
	} `json:"BuildCache"`
}

// Info reads /system/df. It fails on a dial error, an HTTP status other
// than 200 and a decode error.
func (d *Docker) Info(ctx context.Context) (schema.DockerInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/system/df", nil)
	if err != nil {
		return schema.DockerInfo{}, err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return schema.DockerInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return schema.DockerInfo{}, fmt.Errorf("docker api: status %d", resp.StatusCode)
	}
	var df systemDF
	if err := json.NewDecoder(resp.Body).Decode(&df); err != nil {
		return schema.DockerInfo{}, fmt.Errorf("docker api: %w", err)
	}
	return df.info(time.Now()), nil
}

func (df systemDF) info(now time.Time) schema.DockerInfo {
	info := schema.DockerInfo{
		CollectedTS: schema.FormatTS(now),
		Volumes:     len(df.Volumes),
		Images:      len(df.Images),
		Containers:  len(df.Containers),
		BuildCache:  len(df.BuildCache),
	}
	r := &info.Reclaimable
	for _, v := range df.Volumes {
		if v.UsageData != nil && v.UsageData.RefCount == 0 {
			info.VolumesUnused++
			r.Volumes += max(v.UsageData.Size, 0)
		}
	}
	for _, im := range df.Images {
		if im.Containers == 0 {
			info.ImagesUnused++
			r.Images += max(im.Size, 0)
		}
	}
	for _, c := range df.Containers {
		if c.State != "running" {
			info.ContainersStopped++
			r.Containers += max(c.SizeRw, 0)
		}
	}
	for _, b := range df.BuildCache {
		// A shared entry counts in the entry that it shares with.
		if !b.InUse && !b.Shared {
			r.BuildCache += max(b.Size, 0)
		}
	}
	r.Total = r.Volumes + r.Images + r.Containers + r.BuildCache
	return info
}

// Collect is the run of the docker tier runner. A failure gives a block
// with Error set, so the client can tell why there are no counts.
func (d *Docker) Collect(ctx context.Context) (schema.DockerInfo, []string) {
	info, err := d.Info(ctx)
	if err != nil {
		info = schema.DockerInfo{CollectedTS: schema.FormatTS(time.Now()), Error: dockerError(err)}
		rt := d.Runtime(ctx)
		info.Runtime = &rt
		return info, nil
	}
	rt := d.runtimeBlock(ctx, nil)
	info.Runtime = &rt
	return info, nil
}

// Runtime reads the state of the program that runs the engine. An engine
// that answers GET /_ping is running. Else OrbStack tells its state through
// `orb status`, and a refused or missing socket means stopped.
func (d *Docker) Runtime(ctx context.Context) schema.DockerRuntime {
	return d.runtimeBlock(ctx, d.ping(ctx))
}

// runtimeBlock builds the block. A nil pingErr means that the engine answered.
func (d *Docker) runtimeBlock(ctx context.Context, pingErr error) schema.DockerRuntime {
	rt := schema.DockerRuntime{
		Name:    d.runtime,
		State:   schema.RuntimeUnknown,
		Socket:  d.socketLabel(),
		Answers: pingErr == nil,
	}
	if pingErr == nil {
		rt.State = schema.RuntimeRunning
		return rt
	}
	if d.runtime == schema.RuntimeOrbStack && d.orb != nil {
		out, err := d.orb(ctx)
		if err != nil {
			return rt
		}
		switch strings.ToLower(strings.TrimSpace(out)) {
		case "running":
			rt.State = schema.RuntimeRunning
		case "stopped":
			rt.State = schema.RuntimeStopped
		}
		return rt
	}
	if errors.Is(pingErr, syscall.ECONNREFUSED) || errors.Is(pingErr, fs.ErrNotExist) {
		rt.State = schema.RuntimeStopped
	}
	return rt
}

func (d *Docker) ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/_ping", nil)
	if err != nil {
		return err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("docker api: status %d", resp.StatusCode)
	}
	return nil
}

// socketLabel returns the socket path with ~ in place of the home folder.
func (d *Docker) socketLabel() string {
	if d.home != "" {
		if rest, ok := strings.CutPrefix(d.socket, d.home+"/"); ok {
			return "~/" + rest
		}
	}
	return d.socket
}

func dockerError(err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return "permission denied"
	}
	return err.Error()
}

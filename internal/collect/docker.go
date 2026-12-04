package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// Docker reads the usage of a Docker daemon over its unix socket.
type Docker struct {
	socket string
	client *http.Client
}

// FindDocker looks for a Docker socket. The order is DOCKER_HOST (unix://
// only), OrbStack, Docker Desktop, Colima, then /var/run/docker.sock. It
// returns false when no socket exists, and always on Windows.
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
	for _, p := range paths {
		if fi, err := stat(p); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			return newDocker(p), true
		}
	}
	return nil, false
}

func newDocker(socket string) *Docker {
	var dialer net.Dialer
	return &Docker{
		socket: socket,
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
		return schema.DockerInfo{CollectedTS: schema.FormatTS(time.Now()), Error: dockerError(err)}, nil
	}
	return info, nil
}

func dockerError(err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return "permission denied"
	}
	return err.Error()
}

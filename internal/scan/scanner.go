package scan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/disk"

	"github.com/towertail/sampler/pkg/schema"
)

// Config holds the flags of the scan command.
type Config struct {
	// Root is the folder to scan. Empty means the home folder. A
	// leading ~ is the home folder.
	Root     string
	MaxDepth int
	MinBytes int64
	// MinFrac is a fraction of the root bytes. 0 sets no fraction
	// floor. A negative value is the default.
	MinFrac          float64
	ProgressInterval time.Duration
	// Mode is schema.ScanModeFull or schema.ScanModeIncremental. Empty
	// is full. Incremental needs IndexDir.
	Mode string
	// IndexDir is the folder of the size index. Empty reads and writes
	// no index.
	IndexDir string
}

// Defaults of the scan flags.
const (
	DefaultMaxDepth = 6
	DefaultMinBytes = 50_000_000
	DefaultMinFrac  = 0.002
)

// maxIndexAge is the age of the last full walk after which an
// incremental scan does a full walk again.
const maxIndexAge = 7 * 24 * time.Hour

// minDrift is the smallest gap between the change of fs.used and the
// change of the index total that makes a full walk. The gap must also
// be more than 1% of the disk.
const minDrift = 1 << 30

// Scanner runs one scan.
type Scanner struct {
	cfg  Config
	os   string
	home string
	now  func() time.Time
	// fs reads the filesystem that holds the root. Tests replace it.
	fs func(root string) (*schema.ScanFS, error)
	// git checks project folders. Nil gives no project recs.
	git GitCheck
	// Tests set these. See Options.
	open       func(path string) (dirReader, error)
	dirTimeout time.Duration
}

// NewScanner returns a Scanner for cfg.
func NewScanner(cfg Config) *Scanner {
	if cfg.MaxDepth <= 0 {
		cfg.MaxDepth = DefaultMaxDepth
	}
	if cfg.MinBytes <= 0 {
		cfg.MinBytes = DefaultMinBytes
	}
	if cfg.MinFrac < 0 {
		cfg.MinFrac = DefaultMinFrac
	}
	home, _ := os.UserHomeDir()
	s := &Scanner{cfg: cfg, os: runtime.GOOS, home: home, now: time.Now, git: NewGit()}
	s.fs = s.filesystem
	return s
}

// Run scans the root. It returns ctx.Err() when ctx ends first.
func (s *Scanner) Run(ctx context.Context, progress func(schema.ScanProgress)) (schema.ScanResult, error) {
	start := s.now()
	root, err := s.root()
	if err != nil {
		return schema.ScanResult{}, err
	}
	var errs []string
	fsInfo, err := s.fs(root)
	if err != nil {
		errs = append(errs, err.Error())
	}
	opts := s.options(root, fsInfo)

	var store *IndexStore
	if s.cfg.IndexDir != "" {
		store = NewIndexStore(s.cfg.IndexDir)
	}
	var (
		t    *Tree
		inc  *schema.ScanIncremental
		meta = IndexMeta{
			Root: root, OS: s.os, FullTS: start, BuiltTS: start, Source: schema.ScanSourceMtime,
			KeepFileBytes: opts.KeepFileBytes, Globs: opts.Globs,
		}
	)
	if fsInfo != nil {
		meta.FSUsed = fsInfo.Used
	}
	if st, err := lstat(root); err == nil {
		meta.Dev = st.dev
	}
	if store != nil && s.cfg.Mode == schema.ScanModeIncremental {
		inc = &schema.ScanIncremental{Source: schema.ScanSourceMtime}
		var fullTS time.Time
		t, fullTS, err = s.incremental(ctx, store, meta, fsInfo, inc, progress)
		if err != nil {
			return schema.ScanResult{}, err
		}
		if t != nil {
			meta.FullTS = fullTS
		}
	}
	mode := schema.ScanModeIncremental
	if t == nil {
		mode = schema.ScanModeFull
		if t, err = NewWalker(opts).Run(ctx, progress); err != nil {
			return schema.ScanResult{}, err
		}
	}
	if store != nil {
		if err := store.Save(t, meta); err != nil {
			errs = append(errs, "size index: "+err.Error())
		}
	}

	for _, p := range t.Blocked {
		errs = append(errs, fmt.Sprintf("folder did not answer in %s, skipped: %s", defaultDirTimeout, p))
	}

	res := s.result(ctx, t, start, fsInfo, errs, inc)
	if err := ctx.Err(); err != nil {
		return schema.ScanResult{}, err
	}
	if store != nil {
		res.Mode = mode
	}
	if u, err := user.Current(); err == nil {
		res.User = u.Username
	}
	res.Hostname, _ = os.Hostname()
	return res, nil
}

// options returns the walk options for root.
func (s *Scanner) options(root string, fsInfo *schema.ScanFS) Options {
	opts := Options{
		Root:             root,
		OS:               s.os,
		KeepFileBytes:    min(s.cfg.MinBytes, 1<<20),
		Globs:            RulesFor(s.os).Globs(),
		ProgressInterval: s.cfg.ProgressInterval,
		DirTimeout:       s.dirTimeout,
		open:             s.open,
	}
	if fsInfo != nil {
		opts.UsedBytes = fsInfo.Used
	}
	// On macOS the data volume is mounted below / and firmlinked into
	// it. Enter its device, but not its mount path, so that each file
	// counts once.
	if s.os == "darwin" && root == "/" {
		const data = "/System/Volumes/Data"
		if st, err := lstat(data); err == nil {
			opts.Devices = append(opts.Devices, st.dev)
			opts.Skip = append(opts.Skip, data)
		}
	}
	return opts
}

// incremental updates the index of cur.Root. cur holds the facts of
// this scan. It returns a nil tree and sets inc.Fallback when the scan
// must do a full walk. It also returns the time of the last full walk.
func (s *Scanner) incremental(ctx context.Context, store *IndexStore, cur IndexMeta, fsInfo *schema.ScanFS, inc *schema.ScanIncremental, progress func(schema.ScanProgress)) (*Tree, time.Time, error) {
	base, meta, err := store.Load(cur.Root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		inc.Fallback = schema.ScanFallbackNoIndex
		return nil, time.Time{}, nil
	case err != nil:
		inc.Fallback = schema.ScanFallbackIndexBad
		return nil, time.Time{}, nil
	}
	inc.BaseTS = schema.FormatTS(meta.BuiltTS)
	switch {
	case meta.OS != cur.OS || meta.KeepFileBytes != cur.KeepFileBytes || !slices.Equal(meta.Globs, cur.Globs):
		inc.Fallback = schema.ScanFallbackIndexBad
	case meta.Dev != cur.Dev:
		inc.Fallback = schema.ScanFallbackRootChanged
	case cur.BuiltTS.Sub(meta.FullTS) > maxIndexAge:
		inc.Fallback = schema.ScanFallbackIndexOld
	}
	if inc.Fallback != "" {
		return nil, time.Time{}, nil
	}

	before := base.total()
	t, stats, err := NewWalker(s.options(cur.Root, fsInfo)).Update(ctx, base, progress)
	if err != nil {
		return nil, time.Time{}, err
	}
	inc.DirsChecked, inc.DirsRead, inc.FilesChecked = stats.DirsChecked, stats.DirsRead, stats.FilesChecked
	// A small file that grows in place changes no folder. When the
	// root is a mount point, fs.used shows such a change.
	if fsInfo != nil && fsInfo.Mount == cur.Root && meta.FSUsed > 0 {
		gap := (fsInfo.Used - meta.FSUsed) - (t.total() - before)
		if gap < 0 {
			gap = -gap
		}
		if gap > max(minDrift, fsInfo.Total/100) {
			inc.Fallback = schema.ScanFallbackDrift
			return nil, time.Time{}, nil
		}
	}
	return t, meta.FullTS, nil
}

// result prunes the tree, finds the recommendations and makes the
// result line. It does not set the user and the host name.
func (s *Scanner) result(ctx context.Context, t *Tree, start time.Time, fsInfo *schema.ScanFS, errs []string, inc *schema.ScanIncremental) schema.ScanResult {
	floor := t.Prune(s.cfg.MinBytes, s.cfg.MinFrac, s.cfg.MaxDepth)
	t.categorize(s.home)
	recs := RulesFor(s.os).Apply(ctx, t, s.home, start, s.git)
	res := schema.ScanResult{
		T:            schema.ScanLineResult,
		V:            schema.ScanVersion,
		Root:         t.RootPath,
		OS:           s.os,
		Home:         s.home,
		StartedTS:    schema.FormatTS(start),
		DurationMs:   s.now().Sub(start).Milliseconds(),
		Files:        t.Files,
		Dirs:         t.Dirs,
		ScannedBytes: t.Root.bytes,
		FS:           fsInfo,
		NoAccess:     schema.ScanNoAccess{Dirs: t.NoAccess, Count: t.NoAccessCount},
		Tree:         t.Schema(),
		Recs:         recs,
		Errors:       errs,
		Limits:       &schema.ScanLimits{MaxDepth: s.cfg.MaxDepth, MinBytes: floor},
		Incremental:  inc,
	}
	if res.NoAccess.Dirs == nil {
		res.NoAccess.Dirs = []string{}
	}
	if res.Errors == nil {
		res.Errors = []string{}
	}
	if fsInfo != nil && fsInfo.Mount == t.RootPath {
		est := max(0, fsInfo.Used-res.ScannedBytes)
		res.NoAccess.BytesEst = &est
	}
	return res
}

// root returns the clean, absolute root with no symlinks.
func (s *Scanner) root() (string, error) {
	p := s.cfg.Root
	switch {
	case p == "" || p == "~":
		p = s.home
	case strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`):
		p = filepath.Join(s.home, p[2:])
	}
	if p == "" {
		return "", fmt.Errorf("no home folder")
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// filesystem returns the filesystem that holds root: the mount point
// with the longest prefix of root.
func (s *Scanner) filesystem(root string) (*schema.ScanFS, error) {
	// All partitions, so that an overlay root in a container counts.
	parts, err := disk.Partitions(true)
	if err != nil {
		return nil, fmt.Errorf("disk.Partitions: %w", err)
	}
	t := Tree{OS: s.os, sep: string(filepath.Separator)}
	mount := ""
	for _, p := range parts {
		if _, ok := t.rel(p.Mountpoint, root); ok && len(p.Mountpoint) > len(mount) {
			mount = p.Mountpoint
		}
	}
	if mount == "" {
		return nil, fmt.Errorf("no mount point for %s", root)
	}
	u, err := disk.Usage(mount)
	if err != nil {
		return nil, fmt.Errorf("disk.Usage(%s): %w", mount, err)
	}
	return &schema.ScanFS{Mount: mount, Total: int64(u.Total), Used: int64(u.Used), Free: int64(u.Free)}, nil
}

// ParseSize reads a size such as 50MB, 1.5GB or 512KiB. KB, MB, GB and
// TB are powers of 1000. KiB, MiB, GiB and TiB are powers of 1024. A
// number with no unit is bytes.
func ParseSize(v string) (int64, error) {
	units := []struct {
		suffix string
		mult   float64
	}{
		{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40},
		{"KB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12}, {"B", 1},
	}
	s := strings.TrimSpace(v)
	mult := 1.0
	for _, u := range units {
		if n, ok := strings.CutSuffix(strings.ToUpper(s), strings.ToUpper(u.suffix)); ok {
			s, mult = strings.TrimSpace(s[:len(n)]), u.mult
			break
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("bad size %q", v)
	}
	return int64(f * mult), nil
}

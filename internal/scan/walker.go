package scan

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// maxNoAccessPaths is the limit of no_access.dirs in the result.
const maxNoAccessPaths = 50

// racyWindow is the time before a walk in which a folder change is
// "racy": a second change can keep the same mtime, because some
// filesystems keep coarse times.
const racyWindow = 2 * time.Second

// defaultDirTimeout is the longest wait for one folder to open or to
// give its next entries.
const defaultDirTimeout = 30 * time.Second

// dirReader is an open folder.
type dirReader interface {
	ReadDir(n int) ([]fs.DirEntry, error)
	Close() error
}

// Options configure a walk.
type Options struct {
	Root string
	// OS is the GOOS of the host. Tests set it.
	OS string
	// KeepFileBytes is the size from which a file is kept as its own
	// node in the full tree.
	KeepFileBytes int64
	// Globs are file name patterns. The walk adds the size of the
	// matching files of each folder for each pattern.
	Globs            []string
	Workers          int
	ProgressInterval time.Duration
	// UsedBytes goes into each progress line.
	UsedBytes int64
	// Skip holds full paths that the walk does not enter.
	Skip []string
	// Devices holds the devices that the walk can enter, in addition
	// to the device of the root.
	Devices []uint64
	// DirTimeout is the time after which the walk skips a folder that
	// does not answer. 0 is 30 s.
	DirTimeout time.Duration
	// open opens a folder. Nil is os.Open. Tests replace it.
	open func(path string) (dirReader, error)
}

// Walker walks a folder tree with a bounded pool of goroutines.
type Walker struct {
	opts Options
	tree *Tree

	mu       sync.Mutex
	queue    []task
	pending  int
	wake     *sync.Cond
	links    map[[2]uint64]struct{}
	devices  map[uint64]bool
	skip     map[string]bool
	current  atomic.Value
	files    atomic.Int64
	dirs     atomic.Int64
	bytes    atomic.Int64
	noAccess atomic.Int64
	tops     []atomic.Int64
	racyNs   int64

	dirsChecked  atomic.Int64
	dirsRead     atomic.Int64
	filesChecked atomic.Int64
}

// task is one folder in the queue. When check is true, the folder comes
// from an earlier tree, and the walk reads it again only on a change.
type task struct {
	d     *Dir
	check bool
}

// UpdateStats count the work of Walker.Update.
type UpdateStats struct {
	DirsChecked  int64
	DirsRead     int64
	FilesChecked int64
}

// NewWalker returns a Walker for opts.
func NewWalker(opts Options) *Walker {
	if opts.OS == "" {
		opts.OS = runtime.GOOS
	}
	if opts.Workers <= 0 {
		opts.Workers = min(8, runtime.GOMAXPROCS(0)*2)
	}
	if opts.ProgressInterval <= 0 {
		opts.ProgressInterval = time.Second
	}
	if opts.DirTimeout <= 0 {
		opts.DirTimeout = defaultDirTimeout
	}
	if opts.open == nil {
		opts.open = func(p string) (dirReader, error) { return os.Open(p) }
	}
	w := &Walker{
		opts:    opts,
		tree:    newTree(opts.Root, opts.OS),
		links:   map[[2]uint64]struct{}{},
		devices: map[uint64]bool{},
		skip:    map[string]bool{},
	}
	for _, d := range opts.Devices {
		w.devices[d] = true
	}
	for _, p := range opts.Skip {
		w.skip[p] = true
	}
	w.wake = sync.NewCond(&w.mu)
	w.current.Store(opts.Root)
	return w
}

// Run walks the tree. It returns ctx.Err() when ctx ends first.
func (w *Walker) Run(ctx context.Context, progress func(schema.ScanProgress)) (*Tree, error) {
	return w.walk(ctx, task{d: w.tree.Root}, progress)
}

// Update walks the tree again from base, an earlier tree of the same
// root. It reads a folder only when its lstat changed, and it reads new
// folders in full. It changes base and returns it. A file that grows in
// place does not change its folder, so Update reads the size of each
// large file again. It does not see a small file that grows in place.
func (w *Walker) Update(ctx context.Context, base *Tree, progress func(schema.ScanProgress)) (*Tree, UpdateStats, error) {
	if base.RootPath != w.opts.Root || base.OS != w.opts.OS {
		return nil, UpdateStats{}, errors.New("base tree of another root: " + base.RootPath)
	}
	base.NoAccess, base.NoAccessCount, base.Blocked = nil, 0, nil
	w.tree = base
	t, err := w.walk(ctx, task{d: base.Root, check: true}, progress)
	stats := UpdateStats{DirsChecked: w.dirsChecked.Load(), DirsRead: w.dirsRead.Load(), FilesChecked: w.filesChecked.Load()}
	return t, stats, err
}

func (w *Walker) walk(ctx context.Context, first task, progress func(schema.ScanProgress)) (*Tree, error) {
	start := time.Now()
	w.racyNs = start.Add(-racyWindow).UnixNano()
	st, err := lstat(w.opts.Root)
	if err != nil {
		return nil, err
	}
	if !st.dir {
		return nil, errors.New("root is not a folder: " + w.opts.Root)
	}
	w.devices[st.dev] = true

	root := first.d
	if !first.check {
		w.stamp(root, st)
	}
	kids := w.visit(ctx, first, w.opts.Root, nil)
	if slices.Contains(w.tree.Blocked, w.opts.Root) {
		return nil, errors.New("folder did not answer: " + w.opts.Root)
	}
	if root.noAccess {
		return nil, errors.New("no access to " + w.opts.Root)
	}
	w.tops = make([]atomic.Int64, len(root.kids))
	for i, k := range root.kids {
		k.top = i
	}
	w.queue = append(w.queue, kids...)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := make(chan struct{})
	var tick sync.WaitGroup
	if progress != nil {
		tick.Add(1)
		go func() {
			defer tick.Done()
			t := time.NewTicker(w.opts.ProgressInterval)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					progress(w.progress(start))
				}
			}
		}()
	}
	go func() {
		<-ctx.Done()
		w.mu.Lock()
		w.wake.Broadcast()
		w.mu.Unlock()
	}()

	var wg sync.WaitGroup
	for range w.opts.Workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.work(ctx)
		}()
	}
	wg.Wait()
	close(stop)
	tick.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	t := w.tree
	t.Files = w.files.Load()
	t.Dirs = w.dirs.Load()
	t.NoAccessCount = w.noAccess.Load()
	sort.Strings(t.NoAccess)
	sort.Strings(t.Blocked)
	return t, nil
}

// work takes folders from the queue until the queue is empty and no
// worker reads a folder.
func (w *Walker) work(ctx context.Context) {
	var kids []task
	for {
		w.mu.Lock()
		for len(w.queue) == 0 && w.pending > 0 && ctx.Err() == nil {
			w.wake.Wait()
		}
		if ctx.Err() != nil || len(w.queue) == 0 {
			w.wake.Broadcast()
			w.mu.Unlock()
			return
		}
		tk := w.queue[len(w.queue)-1]
		w.queue = w.queue[:len(w.queue)-1]
		w.pending++
		w.mu.Unlock()

		kids = w.visit(ctx, tk, w.tree.Path(tk.d), kids[:0])

		w.mu.Lock()
		w.pending--
		w.queue = append(w.queue, kids...)
		w.wake.Broadcast()
		w.mu.Unlock()
	}
}

// visit reads or checks one folder. It appends the subfolders to queue
// to out.
func (w *Walker) visit(ctx context.Context, tk task, dirPath string, out []task) []task {
	d := tk.d
	if !tk.check {
		w.read(ctx, d, dirPath)
		for _, k := range d.kids {
			out = append(out, task{d: k})
		}
		return out
	}
	w.dirsChecked.Add(1)
	st, err := lstat(dirPath)
	if err == nil && st.dir && d.sameStamp(st) {
		w.keep(d, dirPath)
		for _, k := range d.kids {
			if d.parent != nil {
				k.top = d.top
			}
			out = append(out, task{d: k, check: true})
		}
		return out
	}
	old := make(map[string]*Dir, len(d.kids))
	for _, k := range d.kids {
		old[k.name] = k
	}
	d.clear()
	if err == nil {
		w.stamp(d, st)
	}
	w.read(ctx, d, dirPath)
	for i, k := range d.kids {
		if o := old[k.name]; o != nil {
			o.top = k.top
			d.kids[i] = o
			out = append(out, task{d: o, check: true})
		} else {
			out = append(out, task{d: k})
		}
	}
	return out
}

// stamp keeps the lstat of d. It keeps no mtime for a racy change, so
// that the next update reads the folder again.
func (w *Walker) stamp(d *Dir, st stat) {
	d.setStamp(st)
	if st.mtimeNs >= w.racyNs {
		d.mtimeNs = 0
	}
}

// keep counts a folder with no change from the earlier tree. It reads
// the size of each large file again.
func (w *Walker) keep(d *Dir, dirPath string) {
	w.dirs.Add(1)
	w.current.Store(dirPath)
	if d.noAccess {
		w.addNoAccess(dirPath)
	}
	big := d.big[:0]
	for _, f := range d.big {
		w.filesChecked.Add(1)
		st, err := lstat(w.tree.join(dirPath, f.name))
		if err != nil || !st.regular {
			d.own -= f.bytes
			d.ownFiles--
			w.addGlobs(d, f.name, -f.bytes)
			continue
		}
		if delta := st.alloc - f.bytes; delta != 0 {
			d.own += delta
			w.addGlobs(d, f.name, delta)
			f.bytes = st.alloc
		}
		d.newest = max(d.newest, st.mtimeNs/int64(time.Second))
		if f.bytes >= w.opts.KeepFileBytes {
			big = append(big, f)
		}
	}
	d.big = big
	w.files.Add(d.ownFiles)
	w.bytes.Add(d.own)
	if d.top >= 0 {
		w.tops[d.top].Add(d.own)
	}
}

// read reads one folder. It adds the subfolders to d.kids. The caller
// queues them.
func (w *Walker) read(ctx context.Context, d *Dir, dirPath string) {
	w.dirs.Add(1)
	w.dirsRead.Add(1)
	w.current.Store(dirPath)

	// An open or a read can block with no end, for example on a macOS
	// permission prompt. Go cannot cancel it, so a separate goroutine
	// does it, and the walk can leave that goroutine.
	type batch struct {
		entries []fs.DirEntry
		err     error
	}
	batches := make(chan batch)
	left := make(chan struct{})
	defer close(left)
	go func() {
		send := func(b batch) bool {
			select {
			case batches <- b:
				return true
			case <-left:
				return false
			}
		}
		f, err := w.opts.open(dirPath)
		if err != nil {
			send(batch{err: err})
			return
		}
		defer f.Close()
		for {
			entries, err := f.ReadDir(256)
			if !send(batch{entries, err}) || err != nil {
				return
			}
		}
	}()

	timeout := time.NewTimer(w.opts.DirTimeout)
	defer timeout.Stop()
	for ctx.Err() == nil {
		timeout.Reset(w.opts.DirTimeout)
		select {
		case <-ctx.Done():
			return
		case <-timeout.C:
			w.blocked(d, dirPath)
			return
		case b := <-batches:
			for _, e := range b.entries {
				w.entry(d, dirPath, e)
			}
			if b.err != nil {
				if !errors.Is(b.err, io.EOF) {
					w.denied(d, dirPath, b.err)
				}
				return
			}
		}
	}
}

// blocked records a folder that did not answer in time.
func (w *Walker) blocked(d *Dir, dirPath string) {
	d.noAccess = true
	// No mtime: the next update reads the folder again.
	d.mtimeNs = 0
	w.addNoAccess(dirPath)
	w.mu.Lock()
	if len(w.tree.Blocked) < maxNoAccessPaths {
		w.tree.Blocked = append(w.tree.Blocked, dirPath)
	}
	w.mu.Unlock()
}

func (w *Walker) entry(d *Dir, dirPath string, e fs.DirEntry) {
	name := e.Name()
	full := dirPath + w.tree.sep + name
	if d.parent == nil {
		full = filepath.Join(dirPath, name)
	}
	typ := e.Type()
	if typ&fs.ModeSymlink != 0 || typ&(fs.ModeDevice|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeIrregular) != 0 {
		return
	}
	if typ.IsDir() {
		if w.skip[full] {
			return
		}
		st, err := lstat(full)
		if err != nil || !st.dir {
			return
		}
		if !w.devices[st.dev] {
			return
		}
		w.stamp(d.addDir(name), st)
		if name == ".git" {
			d.marks |= markGit
		}
		return
	}
	st, err := lstat(full)
	if err != nil || st.dir || !st.regular {
		return
	}
	if st.nlink > 1 {
		key := [2]uint64{st.dev, st.ino}
		w.mu.Lock()
		_, seen := w.links[key]
		w.links[key] = struct{}{}
		w.mu.Unlock()
		if seen {
			return
		}
	}
	if projectMarkers[name] {
		d.marks |= markProject
	}
	d.own += st.alloc
	d.ownFiles++
	d.newest = max(d.newest, st.mtimeNs/int64(time.Second))
	if st.alloc >= w.opts.KeepFileBytes && w.opts.KeepFileBytes > 0 {
		d.big = append(d.big, File{name: name, bytes: st.alloc})
	}
	w.addGlobs(d, name, st.alloc)
	w.files.Add(1)
	w.bytes.Add(st.alloc)
	if d.top >= 0 {
		w.tops[d.top].Add(st.alloc)
	}
}

// addGlobs adds n bytes to each glob of d that matches the file name.
func (w *Walker) addGlobs(d *Dir, name string, n int64) {
	for _, g := range w.opts.Globs {
		if ok, _ := path.Match(g, name); ok {
			if d.globs == nil {
				d.globs = map[string]int64{}
			}
			d.globs[g] += n
		}
	}
}

// denied records a folder that the walk cannot read.
func (w *Walker) denied(d *Dir, dirPath string, err error) {
	if !errors.Is(err, fs.ErrPermission) {
		return
	}
	d.noAccess = true
	w.addNoAccess(dirPath)
}

// addNoAccess counts a folder that the walk cannot read.
func (w *Walker) addNoAccess(dirPath string) {
	w.noAccess.Add(1)
	w.mu.Lock()
	if len(w.tree.NoAccess) < maxNoAccessPaths {
		w.tree.NoAccess = append(w.tree.NoAccess, dirPath)
	}
	w.mu.Unlock()
}

func (w *Walker) progress(start time.Time) schema.ScanProgress {
	p := schema.ScanProgress{
		T:            schema.ScanLineProgress,
		V:            schema.ScanVersion,
		Files:        w.files.Load(),
		Dirs:         w.dirs.Load(),
		Bytes:        w.bytes.Load(),
		NoAccessDirs: w.noAccess.Load(),
		Current:      w.current.Load().(string),
		ElapsedMs:    time.Since(start).Milliseconds(),
		UsedBytes:    w.opts.UsedBytes,
		Top:          []schema.ScanTop{},
	}
	root := w.tree.Root
	for i, k := range root.kids {
		if b := w.tops[i].Load(); b > 0 {
			p.Top = append(p.Top, schema.ScanTop{Path: w.tree.Path(k), B: b})
		}
	}
	sort.Slice(p.Top, func(i, j int) bool { return p.Top[i].B > p.Top[j].B })
	if len(p.Top) > 5 {
		p.Top = p.Top[:5]
	}
	return p
}

// projectMarkers are file names that mark a folder as a code project.
var projectMarkers = map[string]bool{
	"package.json":     true,
	"go.mod":           true,
	"Cargo.toml":       true,
	"pyproject.toml":   true,
	"requirements.txt": true,
	"pom.xml":          true,
	"build.gradle":     true,
	"build.gradle.kts": true,
	"Gemfile":          true,
	"composer.json":    true,
	"Package.swift":    true,
	"Makefile":         true,
	"CMakeLists.txt":   true,
}

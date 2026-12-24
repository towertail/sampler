package scan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// projectAge is the idle time before a project folder can go.
const projectAge = 30 * 24 * time.Hour

var (
	// buildDirs hold the output of a compiler.
	buildDirs = []string{".build", "target"}
	// outputDirs have general names, so they can hold a repository.
	outputDirs = []string{"dist", "build", "out", ".venv"}
)

func candidateDir(name string) bool {
	return slices.Contains(buildDirs, name) || slices.Contains(outputDirs, name)
}

// idleSkip reports whether a folder does not show work on a project.
func idleSkip(name string) bool {
	return name == "node_modules" || strings.EqualFold(name, ".git") || candidateDir(name)
}

// GitCheck asks Git about a project folder.
type GitCheck interface {
	// Disposable gives the top of the work tree when Git ignores dir
	// and tracks no file in it.
	Disposable(ctx context.Context, dir string) (top string, err error)
}

// Git is the GitCheck that runs the Git binary.
type Git struct {
	bins    []string
	timeout time.Duration
}

// NewGit returns a Git with fixed binary paths. /usr/bin/git is not one
// of them, because it can open an install dialog.
func NewGit() *Git {
	return &Git{
		bins: []string{
			"/Library/Developer/CommandLineTools/usr/bin/git",
			"/Applications/Xcode.app/Contents/Developer/usr/bin/git",
			"/opt/homebrew/bin/git",
			"/usr/local/bin/git",
		},
		timeout: 10 * time.Second,
	}
}

func (g *Git) bin() (string, error) {
	for _, b := range g.bins {
		if fi, err := os.Stat(b); err == nil && fi.Mode().IsRegular() {
			return b, nil
		}
	}
	return "", errors.New("no Git binary")
}

// run runs one Git command in dir. A repository config can name a
// program, so fsmonitor and hooks are off.
func (g *Git) run(ctx context.Context, dir string, args ...string) (string, error) {
	bin, err := g.bin()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GIT_") }), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("git: %w", ctx.Err())
	}
	return string(out), err
}

// Disposable implements GitCheck. top is a parent of dir in the
// spelling of dir.
func (g *Git) Disposable(ctx context.Context, dir string) (string, error) {
	parent, name := filepath.Dir(dir), filepath.Base(dir)
	out, err := g.run(ctx, parent, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not a Git work tree: %w", err)
	}
	top, err := os.Stat(strings.TrimRight(out, "\r\n"))
	if err != nil {
		return "", err
	}
	// Without case, so that a renamed folder keeps its tracked files.
	out, err = g.run(ctx, parent, "--icase-pathspecs", "ls-files", "-z", "--", name)
	if err != nil {
		return "", fmt.Errorf("git ls-files: %w", err)
	}
	if out != "" {
		return "", fmt.Errorf("git tracks files in %s", name)
	}
	if _, err := g.run(ctx, parent, "check-ignore", "-q", "--", name); err != nil {
		return "", fmt.Errorf("git does not ignore %s: %w", name, err)
	}
	// A config can set the work tree to another folder.
	for p := parent; ; p = filepath.Dir(p) {
		if fi, err := os.Stat(p); err == nil && os.SameFile(fi, top) {
			return p, nil
		}
		if filepath.Dir(p) == p {
			return "", errors.New("the folder is not in its work tree")
		}
	}
}

// CheckProjectDir reads the disk before the delete of a project folder.
// It returns an error when the folder must stay.
func CheckProjectDir(ctx context.Context, git GitCheck, dir, home string, now time.Time) error {
	// The walk does not follow a link, so it needs real paths.
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	top, err := git.Disposable(ctx, dir)
	if err != nil {
		return err
	}
	if top, err = filepath.EvalSymlinks(top); err != nil {
		return err
	}
	topInfo, err := os.Stat(top)
	if err != nil {
		return err
	}
	// A dotfiles repository in the home folder can ignore everything.
	h, err := filepath.EvalSymlinks(home)
	if err != nil {
		return err
	}
	for ; ; h = filepath.Dir(h) {
		fi, err := os.Stat(h)
		if err != nil {
			return err
		}
		if os.SameFile(fi, topInfo) {
			return errors.New("the work tree is the home folder or above it")
		}
		if filepath.Dir(h) == h {
			break
		}
	}

	limit := now.Add(-projectAge)
	walk := func(root string, visit func(d fs.DirEntry) error) error {
		return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case ctx.Err() != nil:
				return ctx.Err()
			case p == root:
				return nil
			}
			if err := visit(d); err != nil || d.IsDir() {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if fi.ModTime().After(limit) {
				return fmt.Errorf("%s changed in the last 30 days", p)
			}
			return nil
		})
	}
	source := func(d fs.DirEntry) error {
		if d.IsDir() && idleSkip(d.Name()) {
			return fs.SkipDir
		}
		return nil
	}
	// The project folder too: it can be below a folder that the walk of
	// the work tree skips.
	for _, root := range []string{top, filepath.Dir(dir)} {
		if err := walk(root, source); err != nil {
			return err
		}
	}
	output := slices.Contains(outputDirs, filepath.Base(dir))
	return walk(dir, func(d fs.DirEntry) error {
		if output && strings.EqualFold(d.Name(), ".git") {
			return errors.New("the folder holds a Git repository")
		}
		return nil
	})
}

// newestSource returns the newest file time of a project.
func (d *Dir) newestSource() int64 {
	n := d.newest
	for _, k := range d.kids {
		if !idleSkip(k.name) {
			n = max(n, k.newestSource())
		}
	}
	return n
}

// holdsRepo reports whether d or a folder below it has a .git folder.
func (d *Dir) holdsRepo() bool {
	return d.marks&markGit != 0 || slices.ContainsFunc(d.kids, (*Dir).holdsRepo)
}

// idleProject reports whether the folder k of a project can go: Git
// ignores it and no file of the project changed since limit.
func (m *Match) idleProject(k *Dir, full string, limit int64) bool {
	if _, ok := m.t.rel(m.home, full); !ok {
		return false
	}
	if k.bytes < minRecBytes || k.latest >= limit || !m.cleanable(full) {
		return false
	}
	if slices.Contains(outputDirs, k.name) && k.holdsRepo() {
		return false
	}
	top, err := m.git.Disposable(m.ctx, full)
	if err != nil {
		return false
	}
	// The work tree of the home folder, or of a folder above it.
	if _, ok := m.t.rel(top, m.home); ok {
		return false
	}
	d := m.t.find(top)
	return d != nil && d.newestSource() < limit && k.parent.newestSource() < limit
}

// projectDirs matches the folders with these names, below the home
// folder, in projects that did not change for the given time. Git
// ignores each one.
func projectDirs(age time.Duration, names ...string) Matcher {
	return Matcher{func(m *Match) []Hit {
		if m.git == nil {
			return nil
		}
		// ~/.claude holds installed plugins, not work of the user.
		closed := []string{m.t.expand("~/Library", m.home), m.t.expand("~/.claude", m.home)}
		isClosed := func(path string) bool {
			return slices.ContainsFunc(closed, func(c string) bool {
				_, in := m.t.rel(c, path)
				return in
			})
		}
		if isClosed(m.t.RootPath) {
			return nil
		}
		limit := m.now.Add(-age).Unix()
		var h Hit
		var walk func(d *Dir, path string)
		walk = func(d *Dir, path string) {
			for _, k := range d.kids {
				if m.ctx.Err() != nil {
					return
				}
				full := m.t.join(path, k.name)
				if isClosed(full) {
					continue
				}
				if d.marks&markProject != 0 && candidateDir(k.name) {
					if slices.Contains(names, k.name) && m.idleProject(k, full, limit) {
						h.addTree(m, k)
					}
					continue
				}
				switch {
				case k.name == ".wt", k.name == ".worktrees", k.name == ".claude":
				case packageDir(k.name):
					continue
				}
				walk(k, full)
			}
		}
		walk(m.t.Root, m.t.RootPath)
		if h.Bytes == 0 {
			return nil
		}
		return []Hit{h}
	}, named(names...)}
}

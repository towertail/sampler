package scan

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeGit gives the work tree top of the folders that Git ignores.
type fakeGit map[string]string

func (g fakeGit) Disposable(_ context.Context, dir string) (string, error) {
	if top, ok := g[dir]; ok {
		return top, nil
	}
	return "", errors.New("not ignored or tracked")
}

func TestProjectDirs(t *testing.T) {
	const home = "/Users/dev"
	// project is a project in dir with a source file and a candidate
	// folder.
	project := func(dir, name string, source, built time.Time) []fakeFile {
		return []fakeFile{
			{dir + "/Makefile", 100, source},
			{dir + "/" + name + "/a.o", 100 * mb, built},
		}
	}
	cases := []struct {
		name  string
		files []fakeFile
		// dir is the candidate and top its work tree, relative to home.
		// An empty top means that Git does not let it go.
		dir, top string
		want     bool
	}{
		{"idle and ignored", project("p/a", "target", stale, stale), "p/a/target", "p/a", true},
		{"output folder", project("p/a", "dist", stale, stale), "p/a/dist", "p/a", true},
		{"active sources", project("p/a", "target", fresh, stale), "p/a/target", "p/a", false},
		{"active elsewhere in the work tree", append(project("p/a", "target", stale, stale), fakeFile{"p/b.go", 1, fresh}), "p/a/target", "p", false},
		{"active build folder", project("p/a", "target", stale, fresh), "p/a/target", "p/a", false},
		{"tracked or not ignored", project("p/a", "target", stale, stale), "p/a/target", "", false},
		{"home work tree", project("p/a", "target", stale, stale), "p/a/target", ".", false},
		{"user folder", project("Documents/a", "target", stale, stale), "Documents/a/target", "Documents/a", false},
		{"nested repository in dist", append(project("p/a", "dist", stale, stale), fakeFile{"p/a/dist/x/.git/HEAD", 1, stale}), "p/a/dist", "p/a", false},
		{"worktree in .wt", project("p/.wt/task/a", ".build", stale, stale), "p/.wt/task/a/.build", "p/.wt/task/a", true},
		{".claude in a project", project("p/.claude/worktrees/a", "target", stale, stale), "p/.claude/worktrees/a/target", "p/.claude/worktrees/a", true},
		{".claude of the home folder", project(".claude/plugins/a", "dist", stale, stale), ".claude/plugins/a/dist", ".claude/plugins/a", false},
		{"outside the home folder", project("../other/a", "target", stale, stale), "../other/a/target", "../other/a", false},
		{"other hidden folder", project("p/.cache/a", "target", stale, stale), "p/.cache/a/target", "p/.cache/a", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// The scan root is above home.
			for i := range c.files {
				c.files[i].path = path.Join("dev", c.files[i].path)
			}
			tree := fakeTree("darwin", "/Users", c.files)
			tree.Prune(DefaultMinBytes, DefaultMinFrac, DefaultMaxDepth)
			git := fakeGit{}
			if c.top != "" {
				git[path.Join(home, c.dir)] = path.Join(home, c.top)
			}
			var got []string
			for _, rec := range RulesFor("darwin").Apply(context.Background(), tree, home, goldenNow, git) {
				for _, it := range rec.Items {
					got = append(got, it.Path)
				}
			}
			want := ""
			if c.want {
				want = path.Join(home, c.dir)
			}
			if strings.Join(got, ",") != want {
				t.Errorf("targets = %v, want %q", got, want)
			}
		})
	}
}

func TestCheckProjectDir(t *testing.T) {
	git := NewGit()
	bin, err := git.bin()
	if err != nil {
		t.Skip(err)
	}
	write := func(t *testing.T, p, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		c := exec.Command(bin, args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	old := time.Now().Add(-60 * 24 * time.Hour)
	age := func(t *testing.T, p string) {
		t.Helper()
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name string
		// change changes the repository after the files are old.
		change func(t *testing.T, repo string)
		// want is a part of the error. Empty means none.
		want string
	}{
		{"idle", func(*testing.T, string) {}, ""},
		{"recent source file", func(t *testing.T, repo string) { write(t, repo+"/src/new.go", "x") }, "30 days"},
		{"recent file in the folder", func(t *testing.T, repo string) { write(t, repo+"/dist/sub/new", "x") }, "30 days"},
		{"tracked file", func(t *testing.T, repo string) { run(t, repo, "add", "-f", "dist/a.js") }, "tracks"},
		{"not ignored", func(t *testing.T, repo string) {
			write(t, repo+"/.gitignore", "")
			age(t, repo+"/.gitignore")
		}, "ignore"},
		{"nested repository", func(t *testing.T, repo string) {
			write(t, repo+"/dist/x/.git", "gitdir: /nowhere\n")
			age(t, repo+"/dist/x/.git")
		}, "repository"},
		{"fsmonitor program does not run", func(t *testing.T, repo string) {
			hook := filepath.Join(t.TempDir(), "hook")
			write(t, hook, "#!/bin/sh\ntouch '"+repo+"/.git/ran'\n")
			run(t, repo, "config", "core.fsmonitor", hook)
		}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := tempRoot(t)
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", home)
			repo := filepath.Join(home, "app")
			write(t, repo+"/.gitignore", "dist/\n")
			write(t, repo+"/src/main.go", "x")
			write(t, repo+"/dist/a.js", "x")
			run(t, repo, "init", "-q")
			run(t, repo, "add", ".gitignore", "src")
			for _, f := range []string{"/.gitignore", "/src/main.go", "/dist/a.js"} {
				age(t, repo+f)
			}
			c.change(t, repo)
			err := CheckProjectDir(context.Background(), git, repo+"/dist", home, time.Now())
			switch {
			case c.want == "" && err != nil:
				t.Errorf("err = %v, want none", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Errorf("err = %v, want %q", err, c.want)
			}
			if _, err := os.Stat(repo + "/.git/ran"); err == nil {
				t.Error("the fsmonitor program ran")
			}
		})
	}
}

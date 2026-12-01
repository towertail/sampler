package attrib

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"
)

const orcaCmd = "orca terminal list --json"

func orcaFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/drivers/orca/terminals.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOrcaTraceChain(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 40327, ppid: 1, name: "Orca"},
		{pid: 61532, ppid: 40327, name: "bash", tty: "ttys001"},
		{pid: 62092, ppid: 61532, name: "claude", env: Env{"ORCA_TERMINAL_HANDLE": "term_x", "ORCA_WORKTREE_ID": "id::/a/b"}},
	}, Sys{})
	if !slices.Equal(driverKinds(ds), []string{"orca", "shell"}) || primaryOf(ds) != "orca" {
		t.Fatalf("stack = %v, primary = %s", driverKinds(ds), primaryOf(ds))
	}
	o := driverOf(ds, "orca")
	if o.PID != 40327 || o.Ctx["terminal"] != "term_x" || o.Ctx["worktree_id"] != "id::b" {
		t.Errorf("orca = %+v", o)
	}
}

func TestOrcaMatchByEnvOnly(t *testing.T) {
	ds := chainDrivers(t, []tp{
		{pid: 100, ppid: 1, name: "launcher"},
		{pid: 900, ppid: 100, name: "claude", env: Env{"ORCA_TERMINAL_HANDLE": "term_x"}},
	}, Sys{})
	if !slices.Equal(driverKinds(ds), []string{"orca"}) || ds[0].PID != 100 {
		t.Errorf("drivers = %+v", ds)
	}
}

func TestOrcaDetailOneCallForAll(t *testing.T) {
	run := &chainRunner{out: map[string]string{orcaCmd: orcaFixture(t)}}
	now := time.Unix(1_800_000_000, 0)
	o := NewOrca(run)
	o.now = func() time.Time { return now }
	for _, h := range []string{"term_synthetic-1", "term_synthetic-2", "term_synthetic-1"} {
		l := o.Detail(context.Background(), Layer{Kind: "orca", Ctx: map[string]string{"terminal": h}})
		if l.Ctx["tab_title"] == "" {
			t.Errorf("no title for %s", h)
		}
	}
	if run.count() != 1 {
		t.Errorf("calls = %d, want 1", run.count())
	}
	now = now.Add(61 * time.Second)
	o.Detail(context.Background(), Layer{Ctx: map[string]string{"terminal": "term_synthetic-1"}})
	if run.count() != 2 {
		t.Errorf("calls after 61 s = %d, want 2", run.count())
	}
}

func TestOrcaDetailFields(t *testing.T) {
	run := &chainRunner{out: map[string]string{orcaCmd: orcaFixture(t)}}
	l := NewOrca(run).Detail(context.Background(), Layer{Kind: "orca", Ctx: map[string]string{"terminal": "term_synthetic-2", "version": "1.4"}})
	want := map[string]string{
		"terminal": "term_synthetic-2", "version": "1.4", "tab_title": "Other tab",
		"workspace": "other", "orphaned": "true",
	}
	if len(l.Ctx) != len(want) {
		t.Errorf("ctx = %v", l.Ctx)
	}
	for k, v := range want {
		if l.Ctx[k] != v {
			t.Errorf("ctx[%s] = %q, want %q", k, l.Ctx[k], v)
		}
	}
}

func TestOrcaDetailError(t *testing.T) {
	run := &chainRunner{out: map[string]string{}}
	o := NewOrca(run)
	in := Layer{Kind: "orca", Ctx: map[string]string{"terminal": "term_x", "version": "1.4"}}
	for i := 0; i < 3; i++ {
		got := o.Detail(context.Background(), in)
		if len(got.Ctx) != 2 || got.Ctx["terminal"] != "term_x" {
			t.Fatalf("ctx = %v, want the match ctx", got.Ctx)
		}
	}
	// One try uses the name and the app path. The error is cached.
	if run.count() != 2 {
		t.Errorf("calls = %d, want 2", run.count())
	}
}

func TestOrcaDetailBadJSON(t *testing.T) {
	o := NewOrca(&chainRunner{out: map[string]string{orcaCmd: "not json"}})
	in := Layer{Ctx: map[string]string{"terminal": "term_x"}}
	if got := o.Detail(context.Background(), in); len(got.Ctx) != 1 {
		t.Errorf("ctx = %v", got.Ctx)
	}
}

func TestOrcaNoRunner(t *testing.T) {
	in := Layer{Ctx: map[string]string{"terminal": "term_x"}}
	if got := NewOrca(nil).Detail(context.Background(), in); len(got.Ctx) != 1 {
		t.Errorf("ctx = %v", got.Ctx)
	}
}

func TestShortWorktreeID(t *testing.T) {
	for in, want := range map[string]string{
		"u::/Users/dev/repo": "u::repo", `u::C:\work\repo`: "u::repo", "plain": "plain",
	} {
		if got := shortWorktreeID(in); got != want {
			t.Errorf("shortWorktreeID(%q) = %q, want %q", in, got, want)
		}
	}
}

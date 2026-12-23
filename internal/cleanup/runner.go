package cleanup

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/towertail/sampler/internal/daemon"
	"github.com/towertail/sampler/internal/scan"
	"github.com/towertail/sampler/pkg/cleanup"
	"github.com/towertail/sampler/pkg/schema"
)

// Ranges of the typed params.
const (
	maxUntilHours = 10 * 365 * 24
	maxUnusedDays = 10 * 365
)

// nonceBytes is the size of an order nonce.
const nonceBytes = 16

// Config is the setup of a Runner. Zero fields get the host values.
type Config struct {
	Home daemon.Home
	// UserHome expands "~" in the host file.
	UserHome  string
	MachineID string
	GOOS      string
	Euid      func() int
	Now       func() time.Time
	Tools     ToolRunner
	// Never replaces the built-in never list. Tests set it.
	Never *NeverList
	// Git checks project folders.
	Git    scan.GitCheck
	Stderr io.Writer
}

// Runner checks and runs signed cleanup orders, one at a time.
type Runner struct {
	cfg   Config
	never NeverList
	log   *Log
	state *State
	busy  sync.Mutex
	// afterCheck runs between the fingerprint check and the open of an
	// item. Tests use it to change the tree.
	afterCheck func()
}

// NewRunner opens cleanup.log and cleanup.state.json.
func NewRunner(cfg Config) (*Runner, error) {
	if cfg.GOOS == "" {
		cfg.GOOS = runtime.GOOS
	}
	if cfg.UserHome == "" {
		cfg.UserHome, _ = os.UserHomeDir()
	}
	if cfg.Euid == nil {
		cfg.Euid = os.Geteuid
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Tools == nil {
		cfg.Tools = NewExecTools()
	}
	if cfg.Git == nil {
		cfg.Git = scan.NewGit()
	}
	if cfg.Stderr == nil {
		cfg.Stderr = io.Discard
	}
	r := &Runner{cfg: cfg}
	if cfg.Never != nil {
		r.never = *cfg.Never
	} else {
		r.never = BuiltinNever(cfg.GOOS, cfg.UserHome)
	}
	if err := os.MkdirAll(cfg.Home.Dir, 0o700); err != nil {
		return nil, err
	}
	var err error
	if r.log, err = OpenLog(cfg.Home.CleanupLogPath()); err != nil {
		return nil, err
	}
	if r.state, err = LoadState(cfg.Home.CleanupStatePath()); err != nil {
		return nil, err
	}
	return r, nil
}

// loadPolicy reads the host file again. Each order reads it.
func (r *Runner) loadPolicy() (Policy, error) {
	return LoadPolicy(r.cfg.Home.CleanupPath(), r.cfg.UserHome, r.cfg.Euid(), r.never)
}

// PolicyReport gives the policy for the server.
func (r *Runner) PolicyReport() schema.CleanupPolicyReport {
	pol, err := r.loadPolicy()
	return pol.Report(r.cfg.GOOS, r.cfg.Euid(), err)
}

// order is one run of Run.
type order struct {
	r         *Runner
	o         schema.CleanupOrder
	start     time.Time
	approvers []string
}

func (x *order) report() schema.CleanupReport {
	return schema.CleanupReport{
		V: schema.CleanupReportVersion, OrderID: x.o.ID, Approvers: append([]string{}, x.approvers...),
		Items: []schema.CleanupItemResult{}, StartedTS: schema.FormatTS(x.start),
	}
}

func (x *order) write(e LogEntry) error {
	e.TS = schema.FormatTS(x.r.cfg.Now())
	e.OrderID = x.o.ID
	err := x.r.log.Write(e)
	if err != nil {
		fmt.Fprintf(x.r.cfg.Stderr, "cleanup: write %s: %v\n", x.r.log.Path(), err)
	}
	return err
}

// refuse writes one log line and gives a refused report.
func (x *order) refuse(code, reason string) schema.CleanupReport {
	rep := x.report()
	rep.State, rep.Code, rep.Reason = schema.CleanupRefused, code, reason
	rep.DurationMs = x.r.cfg.Now().Sub(x.start).Milliseconds()
	_ = x.write(LogEntry{Event: EventRefused, Code: code, Reason: reason, Approvers: x.approvers})
	fmt.Fprintf(x.r.cfg.Stderr, "cleanup: order %s refused: %s: %s\n", x.o.ID, code, reason)
	return rep
}

// Run checks the order and runs its items. A refusal is a report with
// state refused. Each order writes cleanup.log.
func (r *Runner) Run(ctx context.Context, p schema.DiskCleanupPayload) schema.CleanupReport {
	x := &order{r: r, o: p.Order, start: r.cfg.Now()}
	if !r.busy.TryLock() {
		return x.refuse(schema.Busy, "another order runs")
	}
	defer r.busy.Unlock()

	if r.cfg.GOOS != "darwin" && r.cfg.GOOS != "linux" {
		return x.refuse(schema.UnsupportedOS, "cleanup runs only on macOS and Linux")
	}
	if r.cfg.Euid() == 0 {
		return x.refuse(schema.RunsAsRoot, "cleanup does not run as root")
	}
	if r.cfg.UserHome == "" || !filepath.IsAbs(r.cfg.UserHome) {
		return x.refuse(schema.BadPolicy, "the home folder is not known, so the never list is not complete")
	}
	pol, err := r.loadPolicy()
	switch {
	case errors.Is(err, ErrNoPolicy):
		return x.refuse(schema.CleanupOff, err.Error())
	case err != nil:
		return x.refuse(schema.BadPolicy, err.Error())
	case !pol.Enabled:
		return x.refuse(schema.CleanupOff, "cleanup.yaml has enabled: false")
	}

	keys, err := cleanup.VerifyOrder(x.o, p.Approvals, pol.Keys, pol.MinApprovers)
	switch {
	case errors.Is(err, cleanup.ErrUnknownKey):
		return x.refuse(schema.UnknownKey, err.Error())
	case errors.Is(err, cleanup.ErrTooFew):
		return x.refuse(schema.TooFewApprovers, fmt.Sprintf("%v: %d needed", err, pol.MinApprovers))
	case err != nil:
		return x.refuse(schema.BadSignature, err.Error())
	}
	for _, k := range keys {
		x.approvers = append(x.approvers, k.Fingerprint)
	}

	if pol.NodeID == "" || x.o.NodeID != pol.NodeID {
		return x.refuse(schema.WrongHost, "the order is for another node")
	}
	if r.cfg.MachineID == "" || x.o.MachineID != r.cfg.MachineID {
		return x.refuse(schema.WrongHost, "the order is for another machine")
	}

	now := r.cfg.Now()
	issued, expires := time.Unix(x.o.IssuedTS, 0), time.Unix(x.o.ExpiresTS, 0)
	switch {
	case !expires.After(issued) || expires.Sub(issued) > cleanup.MaxOrderTTL:
		return x.refuse(schema.Expired, "the order is valid for more than 15 minutes")
	case issued.After(now.Add(cleanup.ClockSkew)):
		return x.refuse(schema.Expired, "the order is from the future: check the clock")
	case !now.Before(expires):
		return x.refuse(schema.Expired, "the order expired")
	}

	if x.o.V != schema.CleanupOrderVersion {
		return x.refuse(schema.NotAllowed, fmt.Sprintf("order version %d is not known", x.o.V))
	}
	if x.o.ID == "" {
		return x.refuse(schema.NotAllowed, "the order has no id")
	}
	if n, err := base64.RawURLEncoding.Strict().DecodeString(x.o.Nonce); err != nil || len(n) != nonceBytes {
		return x.refuse(schema.Replay, "the nonce is not 16 bytes of base64url")
	}
	// Counters are kept by key fingerprint, not by the text of the id.
	counters := map[string]uint32{}
	for _, a := range p.Approvals {
		n, err := cleanup.SignCount(a)
		if err != nil {
			return x.refuse(schema.BadSignature, err.Error())
		}
		cred, err := base64.RawURLEncoding.Strict().DecodeString(a.CredentialID)
		if err != nil {
			return x.refuse(schema.BadSignature, "bad credential id")
		}
		i := slices.IndexFunc(pol.Keys, func(k cleanup.Key) bool { return bytes.Equal(k.CredentialID, cred) })
		if i < 0 {
			return x.refuse(schema.UnknownKey, cleanup.ErrUnknownKey.Error())
		}
		fp := pol.Keys[i].Fingerprint
		counters[fp] = max(counters[fp], n)
	}
	switch err := r.state.Use(x.o.ID, x.o.Nonce, x.o.ExpiresTS, now, counters); {
	case errors.Is(err, ErrReplay):
		return x.refuse(schema.Replay, err.Error())
	case errors.Is(err, ErrCounter):
		return x.refuse(schema.BadSignature, err.Error())
	case err != nil:
		return x.refuse(schema.BadPolicy, "cannot save the cleanup state: "+err.Error())
	}

	var sum int64
	seen := map[string]bool{}
	for _, it := range x.o.Items {
		if seen[it.ID] {
			return x.refuse(schema.NotAllowed, fmt.Sprintf("item %s is there two times", it.ID))
		}
		seen[it.ID] = true
		if err := r.allowed(pol, it); err != nil {
			return x.refuse(schema.NotAllowed, fmt.Sprintf("item %s: %v", it.ID, err))
		}
		// sum is at most the maximum, so the subtraction cannot overflow.
		if it.Bytes > pol.MaxBytesPerOrder-sum {
			return x.refuse(schema.TooLarge, fmt.Sprintf("the order is more than max_bytes_per_order (%d bytes)", pol.MaxBytesPerOrder))
		}
		sum += it.Bytes
	}

	if err := x.write(LogEntry{Event: EventAccepted, Approvers: x.approvers}); err != nil {
		return x.refuse(schema.BadPolicy, "cannot write cleanup.log: "+err.Error())
	}
	rep := x.report()
	rep.State = schema.CleanupDone
	budget := pol.MaxBytesPerOrder
	stopped := false
	for _, it := range x.o.Items {
		var res schema.CleanupItemResult
		if stopped || ctx.Err() != nil {
			res = schema.CleanupItemResult{ID: it.ID, State: schema.CleanupItemSkipped, Reason: "budget"}
			if ctx.Err() != nil {
				res.Reason = "the sampler stops"
			}
		} else {
			res = r.runItem(ctx, pol, it, &budget)
			stopped = res.Reason == "budget"
		}
		rep.Items = append(rep.Items, res)
		rep.FreedBytes += res.FreedBytes
		_ = x.write(LogEntry{Event: EventItem, ItemID: it.ID, Action: it.Action, Path: it.Path, State: res.State, Reason: res.Reason, Bytes: res.FreedBytes})
	}
	rep.DurationMs = r.cfg.Now().Sub(x.start).Milliseconds()
	_ = x.write(LogEntry{Event: EventDone, Bytes: rep.FreedBytes, Approvers: x.approvers})
	return rep
}

// allowed checks one item against the known actions, the host file and
// the never list.
func (r *Runner) allowed(pol Policy, it schema.CleanupItem) error {
	spec, ok := schema.KnownActions[it.Action]
	if !ok {
		return fmt.Errorf("action %q is not a known action", it.Action)
	}
	if !pol.AllowsAction(it.Action) {
		return fmt.Errorf("cleanup.yaml does not allow the action %s", it.Action)
	}
	if it.Bytes < 0 {
		return errors.New("bytes is less than 0")
	}
	for name, v := range it.Params {
		if !slices.Contains(spec.Params, name) {
			return fmt.Errorf("param %q is not a param of %s", name, it.Action)
		}
		lim := int64(maxUntilHours)
		if name == schema.ParamUnusedDays {
			lim = maxUnusedDays
		}
		if v < 1 || v > lim {
			return fmt.Errorf("param %s %d is out of range", name, v)
		}
	}
	if (it.Glob != "") != (it.Action == schema.ActionDeleteGlob) {
		return errors.New("only delete_glob has a glob")
	}
	if it.Glob != "" {
		if strings.ContainsAny(it.Glob, `/\`) {
			return errors.New("the glob has a separator")
		}
		if _, err := path.Match(it.Glob, ""); err != nil {
			return fmt.Errorf("bad glob: %v", err)
		}
	}
	if !spec.Deletes {
		return nil
	}
	if !filepath.IsAbs(it.Path) || filepath.Clean(it.Path) != it.Path {
		return fmt.Errorf("path %q is not a clean absolute path", it.Path)
	}
	if it.FP.Kind != schema.FingerprintDir && it.FP.Kind != schema.FingerprintFile {
		return errors.New("the item has no fingerprint")
	}
	if it.FP.Kind == schema.FingerprintFile && it.Action != schema.ActionDeleteTree {
		return fmt.Errorf("%s needs a folder", it.Action)
	}
	if _, ok := pol.Root(it.Path); !ok {
		return fmt.Errorf("path %s is not in an allow root", it.Path)
	}
	if r.never.Blocks(it.Path) {
		return fmt.Errorf("path %s is on the never list", it.Path)
	}
	return nil
}

func skipped(id, reason string) schema.CleanupItemResult {
	return schema.CleanupItemResult{ID: id, State: schema.CleanupItemSkipped, Reason: reason}
}

func failed(id string, err error) schema.CleanupItemResult {
	return schema.CleanupItemResult{ID: id, State: schema.CleanupItemFailed, Reason: shortReason(err.Error())}
}

// maxReason is the longest reason of an item.
const maxReason = 500

func shortReason(s string) string {
	s = strings.ReplaceAll(s, "\n", "; ")
	if len(s) > maxReason {
		s = s[:maxReason] + "…"
	}
	return s
}

// runItem runs one checked item. budget is the bytes left of
// max_bytes_per_order. The reason "budget" stops the next items.
func (r *Runner) runItem(ctx context.Context, pol Policy, it schema.CleanupItem, budget *int64) schema.CleanupItemResult {
	if !schema.KnownActions[it.Action].Deletes {
		if it.Bytes > *budget {
			return skipped(it.ID, "budget")
		}
		*budget -= it.Bytes
		if _, err := r.cfg.Tools.Run(ctx, it.Action, it.Params); err != nil {
			return failed(it.ID, err)
		}
		return schema.CleanupItemResult{ID: it.ID, State: schema.CleanupItemDeleted}
	}

	rootPath, _ := pol.Root(it.Path)
	real, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		return skipped(it.ID, "allow root: "+err.Error())
	}
	if r.never.Blocks(real) {
		return skipped(it.ID, "the allow root goes to "+real+", which is on the never list")
	}
	root, err := os.OpenRoot(real)
	if err != nil {
		return skipped(it.ID, "allow root: "+err.Error())
	}
	defer root.Close()
	rfi, err := root.Lstat(".")
	if err != nil {
		return skipped(it.ID, "allow root: "+err.Error())
	}
	rootDev, _, ok := fileID(rfi)
	if !ok {
		return skipped(it.ID, "allow root: no device")
	}
	rel, err := filepath.Rel(rootPath, it.Path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return skipped(it.ID, "the path is not in the allow root")
	}
	rel = filepath.ToSlash(rel)

	if rp, err := fdPath(root); err != nil || r.never.Blocks(rp) {
		return skipped(it.ID, "the real path of the allow root is on the never list, or it is not known")
	}
	// The folder mtime of a cache changes all the time. A project folder
	// is build output too, but it must not change.
	rule, _ := ruleOf(r.cfg.GOOS, it.ID)
	cache := !rule.Project && (rule.Kind == schema.KindCache || rule.Kind == schema.KindBuildOutput)
	if err := checkItem(root, rootDev, rel, it, cache); err != nil {
		return skipped(it.ID, shortReason(err.Error()))
	}
	if rule.Project {
		if err := scan.CheckProjectDir(ctx, r.cfg.Git, it.Path, r.cfg.UserHome, r.cfg.Now()); err != nil {
			return skipped(it.ID, shortReason(err.Error()))
		}
	}
	if r.afterCheck != nil {
		r.afterCheck()
	}
	dir, name, err := openItem(root, rel, it)
	if err != nil {
		return skipped(it.ID, shortReason(err.Error()))
	}
	defer dir.Close()
	rp, err := fdPath(dir)
	if err == nil && name != "" {
		rp = filepath.Join(rp, name)
	}
	if err != nil || r.never.Blocks(rp) {
		return skipped(it.ID, "the real path of the item is on the never list, or it is not known")
	}

	w := devWalk{dev: rootDev, never: r.never.ids()}
	now := r.cfg.Now()
	n, err := measure(w, dir, name, it, now, maxFolderBytes(it.Bytes))
	switch {
	case errors.Is(err, ErrTooBig):
		return skipped(it.ID, fmt.Sprintf("%v: more than %d bytes (the order has %d)", ErrChanged, maxFolderBytes(it.Bytes), it.Bytes))
	case err != nil:
		return failed(it.ID, err)
	}
	if n > *budget {
		return skipped(it.ID, "budget")
	}
	freed, err := deleteItem(w, root, rel, dir, name, it, now)
	*budget -= freed
	if err != nil {
		res := failed(it.ID, err)
		res.FreedBytes = freed
		return res
	}
	return schema.CleanupItemResult{ID: it.ID, State: schema.CleanupItemDeleted, FreedBytes: freed}
}

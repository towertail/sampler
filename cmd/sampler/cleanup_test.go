package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/towertail/sampler/internal/cleanup"
	"github.com/towertail/sampler/internal/daemon"
	pkgcleanup "github.com/towertail/sampler/pkg/cleanup"
	"github.com/towertail/sampler/pkg/cleanup/cleanuptest"
	"github.com/towertail/sampler/pkg/schema"
)

// cleanupEnvTest sets the hooks and gives a user home and a sampler home.
func cleanupEnvTest(t *testing.T) (string, daemon.Home) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("cleanup runs only on macOS and Linux")
	}
	userHome, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := daemon.Home{Dir: filepath.Join(userHome, ".towertail")}
	oldEuid, oldHome, oldNever, oldIn := cleanupEuid, cleanupUserHome, cleanupNever, stdin
	cleanupUserHome = func() (string, error) { return userHome, nil }
	// The Linux list does not block the macOS temp folder (/private).
	cleanupNever = func(_, home string) cleanup.NeverList { return cleanup.BuiltinNever("linux", home) }
	t.Cleanup(func() { cleanupEuid, cleanupUserHome, cleanupNever, stdin = oldEuid, oldHome, oldNever, oldIn })
	return userHome, h
}

func runCleanup(t *testing.T, in string, args ...string) (int, string) {
	t.Helper()
	stdin = strings.NewReader(in)
	var out, errb bytes.Buffer
	code := run(append([]string{"cleanup"}, args...), &out, &errb)
	return code, out.String() + errb.String()
}

func TestCleanupInit(t *testing.T) {
	userHome, h := cleanupEnvTest(t)
	allow := filepath.Join(userHome, "caches")
	if code, out := runCleanup(t, "", "init", "--home", h.Dir, "--allow", allow, "--max-bytes", "10GB"); code != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
	fi, err := os.Stat(h.CleanupPath())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v, %v", fi, err)
	}
	pol, err := cleanup.LoadPolicy(h.CleanupPath(), userHome, os.Geteuid(), cleanup.BuiltinNever("linux", userHome))
	if err != nil || pol.Enabled || len(pol.Allow) != 1 || pol.MaxBytesPerOrder != 10_000_000_000 {
		t.Errorf("policy = %+v, %v", pol, err)
	}
	if code, _ := runCleanup(t, "", "init", "--home", h.Dir); code != 2 {
		t.Errorf("second init: code %d, want 2", code)
	}
	os.Remove(h.CleanupPath())
	if code, out := runCleanup(t, "", "init", "--home", h.Dir, "--allow", filepath.Join(userHome, ".ssh")); code != 2 || !strings.Contains(out, "never list") {
		t.Errorf("never list root: code %d: %s", code, out)
	}
	if code, _ := runCleanup(t, "", "init", "--home", h.Dir, "--action", "rm"); code != 2 {
		t.Errorf("unknown action: code %d", code)
	}
	if _, err := os.Stat(h.CleanupPath()); err == nil {
		t.Error("a bad init wrote the file")
	}
}

func TestCleanupTrustLocal(t *testing.T) {
	_, h := cleanupEnvTest(t)
	if code, out := runCleanup(t, "", "init", "--home", h.Dir, "--enable"); code != 0 {
		t.Fatal(out)
	}
	a := cleanuptest.New("towertail.com", "https://app.towertail.com")
	key := base64.StdEncoding.EncodeToString(a.SPKI())
	code, out := runCleanup(t, key, "trust", "--home", h.Dir, "--key-file", "-", "--credential-id", a.CredentialID(),
		"--rp-id", "towertail.com", "--origin", "https://app.towertail.com", "--name", "Mac (Touch ID)", "--node-id", "node-1", "--yes")
	fp := pkgcleanup.Fingerprint(a.SPKI())
	if code != 0 || !strings.Contains(out, fp) {
		t.Fatalf("code %d: %s", code, out)
	}
	f, err := cleanup.ReadFile(h.CleanupPath(), os.Geteuid())
	if err != nil || len(f.Approvers) != 1 || f.Approvers[0].Fingerprint != fp || f.NodeID != "node-1" {
		t.Fatalf("file = %+v, %v", f, err)
	}
	if fi, _ := os.Stat(h.CleanupPath()); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if code, out := runCleanup(t, "", "status", "--home", h.Dir); code != 0 || !strings.Contains(out, fp) || !strings.Contains(out, "Never") {
		t.Errorf("status: code %d: %s", code, out)
	}
	if code, out := runCleanup(t, "", "untrust", "--home", h.Dir, fp); code != 0 {
		t.Errorf("untrust: code %d: %s", code, out)
	}
	if f, _ := cleanup.ReadFile(h.CleanupPath(), os.Geteuid()); len(f.Approvers) != 0 {
		t.Errorf("approvers after untrust = %v", f.Approvers)
	}
	if code, _ := runCleanup(t, "", "untrust", "--home", h.Dir, fp); code != 1 {
		t.Errorf("untrust again: code %d, want 1", code)
	}
}

func TestCleanupTrustNotSetUp(t *testing.T) {
	_, h := cleanupEnvTest(t)
	if code, out := runCleanup(t, "", "trust", "--home", h.Dir); code != 2 || !strings.Contains(out, "cleanup init") {
		t.Errorf("code %d: %s", code, out)
	}
	if code, _ := runCleanup(t, "", "status", "--home", h.Dir); code != 2 {
		t.Errorf("status: code %d", code)
	}
}

// trustServer gives a code, one waiting poll, then the key.
type trustServer struct {
	mu    sync.Mutex
	key   schema.CleanupTrustKey
	polls int
	start schema.CleanupTrustStart
	// code and expires replace the default code and expiry.
	code, expires string
}

func (s *trustServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/sampler/cleanup-trust":
		_ = json.NewDecoder(r.Body).Decode(&s.start)
		res := schema.CleanupTrustStartResponse{PairingID: "p1", Code: "K7QX9M", ExpiresTS: "2026-12-11T12:00:00Z"}
		if s.code != "" {
			res.Code, res.ExpiresTS = s.code, s.expires
		}
		_ = json.NewEncoder(w).Encode(res)
	case r.Method == http.MethodGet && r.URL.Path == "/v1/sampler/cleanup-trust/p1":
		s.polls++
		if s.polls == 1 {
			_ = json.NewEncoder(w).Encode(schema.CleanupTrustPoll{State: schema.TrustWaiting})
			return
		}
		k := s.key
		_ = json.NewEncoder(w).Encode(schema.CleanupTrustPoll{State: schema.TrustReady, Key: &k})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestCleanupTrustServer(t *testing.T) {
	oldEvery := trustPollEvery
	trustPollEvery = 5 * time.Millisecond
	t.Cleanup(func() { trustPollEvery = oldEvery })
	for _, answer := range []string{"y", "n"} {
		t.Run(answer, func(t *testing.T) {
			_, h := cleanupEnvTest(t)
			if code, out := runCleanup(t, "", "init", "--home", h.Dir); code != 0 {
				t.Fatal(out)
			}
			a := cleanuptest.New("towertail.com", "https://app.towertail.com")
			srv := &trustServer{key: schema.CleanupTrustKey{
				Name: "Fritz MacBook", User: "fritz@example.com", CredentialID: a.CredentialID(),
				PublicKey: base64.StdEncoding.EncodeToString(a.SPKI()), RPID: "towertail.com",
				Origins: []string{"https://app.towertail.com"}, NodeID: "node-9",
			}}
			hs := httptest.NewServer(srv)
			t.Cleanup(hs.Close)
			if err := h.SaveConfig(daemon.StartConfig{Endpoint: hs.URL}); err != nil {
				t.Fatal(err)
			}
			if err := h.SaveToken("tok"); err != nil {
				t.Fatal(err)
			}
			code, out := runCleanup(t, answer+"\n", "trust", "--home", h.Dir, "--name", "host-a")
			fp := pkgcleanup.Fingerprint(a.SPKI())
			if !strings.Contains(out, "K7QX9M") || !strings.Contains(out, fp) || !strings.Contains(out, "fritz@example.com") {
				t.Errorf("out = %s", out)
			}
			f, err := cleanup.ReadFile(h.CleanupPath(), os.Geteuid())
			if err != nil {
				t.Fatal(err)
			}
			if answer == "y" {
				if code != 0 || len(f.Approvers) != 1 || f.Approvers[0].Fingerprint != fp || f.NodeID != "node-9" {
					t.Errorf("code %d, file = %+v", code, f)
				}
			} else if code != 1 || len(f.Approvers) != 0 || f.NodeID != "" {
				t.Errorf("code %d, file = %+v", code, f)
			}
			if srv.start.Name != "host-a" {
				t.Errorf("start = %+v", srv.start)
			}
		})
	}
}

// A server must not change the trust prompt with terminal codes.
func TestCleanupTrustServerControlChars(t *testing.T) {
	oldEvery := trustPollEvery
	trustPollEvery = 5 * time.Millisecond
	t.Cleanup(func() { trustPollEvery = oldEvery })
	fake := "\n\x1b[2KFingerprint: SHA256:fake\x1b[8m"
	cases := []struct {
		name, keyName, user, code string
		trusted                   bool
	}{
		{"newline and ESC in name", "MacBook" + fake, "fritz@example.com", "", false},
		{"OSC in user", "MacBook", "fritz\x1b]0;x\x07@example.com", "", false},
		{"C1 in name", "Mac\u009bBook", "fritz@example.com", "", false},
		{"bidi in user", "MacBook", "fritz\u202e@example.com", "", false},
		{"ESC in code and expiry", "MacBook", "fritz@example.com", "K7\x1b[2J\rQX9M", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, h := cleanupEnvTest(t)
			if code, out := runCleanup(t, "", "init", "--home", h.Dir); code != 0 {
				t.Fatal(out)
			}
			a := cleanuptest.New("towertail.com", "https://app.towertail.com")
			srv := &trustServer{key: schema.CleanupTrustKey{
				Name: c.keyName, User: c.user, CredentialID: a.CredentialID(),
				PublicKey: base64.StdEncoding.EncodeToString(a.SPKI()), RPID: "towertail.com",
				Origins: []string{"https://app.towertail.com"}, NodeID: "node-9",
			}, code: c.code, expires: "2026-12-11\x1b[1A\nT12:00:00Z"}
			hs := httptest.NewServer(srv)
			t.Cleanup(hs.Close)
			if err := h.SaveConfig(daemon.StartConfig{Endpoint: hs.URL}); err != nil {
				t.Fatal(err)
			}
			if err := h.SaveToken("tok"); err != nil {
				t.Fatal(err)
			}
			code, out := runCleanup(t, "y\n", "trust", "--home", h.Dir, "--name", "host-a")
			if strings.ContainsAny(out, "\x1b\x07\r\u009b\u202e") || strings.Contains(out, "SHA256:fake") {
				t.Errorf("control characters or the fake line are in the output: %q", out)
			}
			f, err := cleanup.ReadFile(h.CleanupPath(), os.Geteuid())
			if err != nil {
				t.Fatal(err)
			}
			if !c.trusted {
				if code != 1 || len(f.Approvers) != 0 || f.NodeID != "" {
					t.Errorf("code %d, file = %+v", code, f)
				}
				return
			}
			if code != 0 || len(f.Approvers) != 1 || !strings.Contains(out, "Code: K7[2JQX9M\n") || !strings.Contains(out, "2026-12-11[1AT12:00:00Z") {
				t.Errorf("code %d, out = %q", code, out)
			}
		})
	}
}

func TestCleanupLocalNameControlChars(t *testing.T) {
	userHome, h := cleanupEnvTest(t)
	if code, out := runCleanup(t, "", "init", "--home", h.Dir); code != 0 {
		t.Fatal(out)
	}
	a := cleanuptest.New("towertail.com", "https://app.towertail.com")
	kf := filepath.Join(userHome, "key.txt")
	if err := os.WriteFile(kf, []byte(base64.StdEncoding.EncodeToString(a.SPKI())), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := runCleanup(t, "", "trust", "--home", h.Dir, "--key-file", kf, "--credential-id", a.CredentialID(),
		"--rp-id", "towertail.com", "--origin", "https://app.towertail.com", "--name", "a\x1b[2Kb", "--yes")
	if code == 0 || strings.Contains(out, "\x1b") {
		t.Errorf("code %d: %q", code, out)
	}
}

func TestCleanupNoHome(t *testing.T) {
	_, h := cleanupEnvTest(t)
	for _, home := range []string{"", "rel/home"} {
		cleanupUserHome = func() (string, error) { return home, nil }
		for _, args := range [][]string{{"init"}, {"status"}} {
			code, out := runCleanup(t, "", append(args, "--home", h.Dir)...)
			if code != 2 || !strings.Contains(out, "home folder") {
				t.Errorf("home %q, %v: code %d: %s", home, args, code, out)
			}
		}
	}
	if _, err := os.Stat(h.CleanupPath()); err == nil {
		t.Error("init wrote the file with no home folder")
	}
}

func TestCleanupTrustServerNoYes(t *testing.T) {
	_, h := cleanupEnvTest(t)
	if code, out := runCleanup(t, "", "init", "--home", h.Dir); code != 0 {
		t.Fatal(out)
	}
	if code, out := runCleanup(t, "", "trust", "--home", h.Dir, "--yes"); code != 2 || !strings.Contains(out, "compare") {
		t.Errorf("code %d: %s", code, out)
	}
}

// A sampler of root accepts stops and key pairing, but no cleanup.
func TestCleanupSetRootEnable(t *testing.T) {
	_, h := cleanupEnvTest(t)
	cleanupEuid = func() int { return 0 }
	for _, args := range [][]string{{"init"}, {"set", "--enable"}, {"set", "--stop", "--enable"}} {
		code, out := runCleanup(t, "", append(args, "--home", h.Dir)...)
		if code != 2 || !strings.Contains(out, "root") {
			t.Errorf("%v: code %d: %s", args, code, out)
		}
	}
	if _, err := os.Stat(h.CleanupPath()); err == nil {
		t.Fatal("cleanup as root wrote the file")
	}
	// The report refuses the file here, because its owner is not uid 0.
	code, out := runCleanup(t, "", "set", "--home", h.Dir, "--stop")
	if f, err := cleanup.ReadFile(h.CleanupPath(), os.Geteuid()); code != 0 || err != nil || !f.StopEnabled || f.Enabled {
		t.Errorf("set --stop: code %d: %s, file = %+v, %v", code, out, f, err)
	}
}

// setCleanup runs cleanup set and gives the printed report.
func setCleanup(t *testing.T, h daemon.Home, args ...string) schema.CleanupPolicyReport {
	t.Helper()
	code, out := runCleanup(t, "", append([]string{"set", "--home", h.Dir}, args...)...)
	var rep schema.CleanupPolicyReport
	if err := json.Unmarshal([]byte(out), &rep); code != 0 || err != nil {
		t.Fatalf("set %v: code %d: %s", args, code, out)
	}
	return rep
}

func TestCleanupSetKeepsOtherSwitch(t *testing.T) {
	userHome, h := cleanupEnvTest(t)
	a, b := filepath.Join(userHome, "a,b"), filepath.Join(userHome, "c")
	steps := []struct {
		args          []string
		enabled, stop bool
		allow         []string
	}{
		{[]string{"--stop"}, false, true, nil},
		{[]string{"--enable", "--allow", a}, true, true, []string{a}},
		{[]string{"--stop=false"}, true, false, []string{a}},
		{[]string{"--stop", "--allow", b}, true, true, []string{b}},
		{[]string{"--enable=false"}, false, true, []string{b}},
		{[]string{"--max-bytes", "1GB"}, false, true, []string{b}},
	}
	for _, s := range steps {
		rep := setCleanup(t, h, s.args...)
		f, err := cleanup.ReadFile(h.CleanupPath(), os.Geteuid())
		if err != nil || f.Enabled != s.enabled || f.StopEnabled != s.stop || !slices.Equal(f.Allow, s.allow) {
			t.Fatalf("%v: file = %+v, %v", s.args, f, err)
		}
		if rep.StopEnabled != s.stop {
			t.Errorf("%v: report = %+v", s.args, rep)
		}
	}
}

func TestCleanupSetNoFlagsWritesNothing(t *testing.T) {
	_, h := cleanupEnvTest(t)
	setCleanup(t, h)
	if _, err := os.Stat(h.CleanupPath()); err == nil {
		t.Fatal("set with no flag made the file")
	}
	// A comment stays only when nothing writes the file again.
	if err := os.MkdirAll(h.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	before := []byte("# mine\nstop_enabled: true\n")
	if err := os.WriteFile(h.CleanupPath(), before, 0o600); err != nil {
		t.Fatal(err)
	}
	setCleanup(t, h)
	if got, _ := os.ReadFile(h.CleanupPath()); !bytes.Equal(got, before) {
		t.Errorf("file = %q", got)
	}
}

func TestCleanupSetBadFolder(t *testing.T) {
	userHome, h := cleanupEnvTest(t)
	setCleanup(t, h, "--enable")
	before, err := os.ReadFile(h.CleanupPath())
	if err != nil {
		t.Fatal(err)
	}
	code, out := runCleanup(t, "", "set", "--home", h.Dir, "--stop", "--allow", filepath.Join(userHome, ".ssh"))
	if code != 2 || !strings.Contains(out, "never list") {
		t.Errorf("code %d: %s", code, out)
	}
	if got, _ := os.ReadFile(h.CleanupPath()); !bytes.Equal(got, before) {
		t.Errorf("file = %q", got)
	}
}

// pairTest gives a home with a server that has a key, and an open pairing.
func pairTest(t *testing.T) (daemon.Home, *trustServer, string) {
	t.Helper()
	oldEvery, oldFor := trustPollEvery, pairWaitFor
	trustPollEvery = 5 * time.Millisecond
	t.Cleanup(func() { trustPollEvery, pairWaitFor = oldEvery, oldFor })
	_, h := cleanupEnvTest(t)
	a := cleanuptest.New("towertail.com", "https://app.towertail.com")
	srv := &trustServer{key: schema.CleanupTrustKey{
		Name: "Fritz MacBook", User: "fritz@example.com", CredentialID: a.CredentialID(),
		PublicKey: base64.StdEncoding.EncodeToString(a.SPKI()), RPID: "towertail.com",
		Origins: []string{"https://app.towertail.com"}, NodeID: "node-9",
	}, code: "ABC234", expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	if err := h.SaveConfig(daemon.StartConfig{Endpoint: hs.URL}); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveToken("tok"); err != nil {
		t.Fatal(err)
	}
	code, out := runCleanup(t, "", "pair", "start", "--home", h.Dir, "--name", "host-a")
	if want := `{"code":"ABC234","expires_ts":"` + srv.expires + `"}` + "\n"; code != 0 || out != want || srv.start.Name != "host-a" {
		t.Fatalf("pair start: code %d: %s", code, out)
	}
	return h, srv, pkgcleanup.Fingerprint(a.SPKI())
}

func pairWait(t *testing.T, h daemon.Home) pairState {
	t.Helper()
	code, out := runCleanup(t, "", "pair", "wait", "--home", h.Dir)
	var st pairState
	if err := json.Unmarshal([]byte(out), &st); code != 0 || err != nil {
		t.Fatalf("pair wait: code %d: %s", code, out)
	}
	return st
}

func TestCleanupPairAccept(t *testing.T) {
	h, _, fp := pairTest(t)
	if st := pairWait(t, h); st != (pairState{schema.TrustReady, "Fritz MacBook", "fritz@example.com", fp}) {
		t.Fatalf("wait = %+v", st)
	}
	if _, err := os.Stat(h.CleanupPath()); err == nil {
		t.Fatal("wait pinned the key")
	}
	code, out := runCleanup(t, "", "pair", "accept", "--home", h.Dir, fp)
	if code != 0 || !strings.Contains(out, fp) {
		t.Fatalf("accept: code %d: %s", code, out)
	}
	f, err := cleanup.ReadFile(h.CleanupPath(), os.Geteuid())
	if err != nil || len(f.Approvers) != 1 || f.Approvers[0].Fingerprint != fp || f.NodeID != "node-9" || f.Enabled || f.StopEnabled {
		t.Errorf("file = %+v, %v", f, err)
	}
	if _, err := os.Stat(h.CleanupPairPath()); err == nil {
		t.Error("the pairing stays after accept")
	}
}

func TestCleanupPairAcceptWrongFingerprint(t *testing.T) {
	h, _, fp := pairTest(t)
	if code, out := runCleanup(t, "", "pair", "accept", "--home", h.Dir, fp); code != 1 {
		t.Errorf("accept before wait: code %d: %s", code, out)
	}
	pairWait(t, h)
	for want, args := range map[int][]string{1: {"SHA256:other"}, 2: nil} {
		if code, out := runCleanup(t, "", append([]string{"pair", "accept", "--home", h.Dir}, args...)...); code != want {
			t.Errorf("accept %v: code %d: %s", args, code, out)
		}
	}
	if _, err := os.Stat(h.CleanupPath()); err == nil {
		t.Error("a wrong fingerprint pinned a key")
	}
}

// The approver gives the key once, so a second wait reads the saved one.
func TestCleanupPairWaitKeepsKey(t *testing.T) {
	h, srv, _ := pairTest(t)
	pairWaitFor = time.Nanosecond
	if st := pairWait(t, h); st.State != schema.TrustWaiting {
		t.Fatalf("first wait = %+v", st)
	}
	pairWaitFor = time.Minute
	first := pairWait(t, h)
	polls := srv.polls
	if second := pairWait(t, h); first.State != schema.TrustReady || second != first || srv.polls != polls {
		t.Errorf("first = %+v, second = %+v, polls %d then %d", first, second, polls, srv.polls)
	}
}

func TestCleanupPairDrop(t *testing.T) {
	h, _, fp := pairTest(t)
	pairWait(t, h)
	if code, out := runCleanup(t, "", "pair", "drop", "--home", h.Dir); code != 0 || out != "{}\n" {
		t.Fatalf("drop: code %d: %s", code, out)
	}
	for _, args := range [][]string{{"wait"}, {"accept", fp}} {
		if code, out := runCleanup(t, "", append([]string{"pair", args[0], "--home", h.Dir}, args[1:]...)...); code != 1 {
			t.Errorf("%v after drop: code %d: %s", args, code, out)
		}
	}
}

func TestCleanupPairExpired(t *testing.T) {
	h, _, fp := pairTest(t)
	pairWait(t, h)
	p, err := cleanup.LoadPending(h.CleanupPairPath(), os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	p.ExpiresTS = time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
	if err := p.Save(h.CleanupPairPath()); err != nil {
		t.Fatal(err)
	}
	if code, out := runCleanup(t, "", "pair", "accept", "--home", h.Dir, fp); code != 1 || !strings.Contains(out, "expired") {
		t.Errorf("accept: code %d: %s", code, out)
	}
	if _, err := os.Stat(h.CleanupPath()); err == nil {
		t.Error("an expired pairing pinned a key")
	}
}

func TestCleanupPushOffWithoutFile(t *testing.T) {
	_, h := cleanupEnvTest(t)
	fn, pol, stop := cleanupPush(h, &bytes.Buffer{})
	if fn != nil || pol != nil || stop != nil {
		t.Error("cleanup is on without cleanup.yaml")
	}
	if code, out := runCleanup(t, "", "init", "--home", h.Dir); code != 0 {
		t.Fatal(out)
	}
	fn, pol, stop = cleanupPush(h, &bytes.Buffer{})
	if fn == nil || pol == nil || stop == nil {
		t.Fatal("cleanup is off with cleanup.yaml")
	}
	if r := pol(); r.Enabled || r.OS != runtime.GOOS {
		t.Errorf("policy = %+v", r)
	}
}

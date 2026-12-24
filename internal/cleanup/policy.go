package cleanup

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/towertail/sampler/internal/scan"
	"github.com/towertail/sampler/pkg/cleanup"
	"github.com/towertail/sampler/pkg/schema"
)

var (
	// ErrNoPolicy means that the host file is not there: cleanup is off.
	ErrNoPolicy = errors.New("no cleanup.yaml: cleanup is off")
	// ErrPolicyPerm means that the host file or its folder is not safe.
	ErrPolicyPerm = errors.New("cleanup.yaml is not safe")
	// ErrPolicyBad means that the host file has a bad value.
	ErrPolicyBad = errors.New("cleanup.yaml is bad")
)

// maxFileBytes is the largest host file that the sampler reads.
const maxFileBytes = 1 << 20

// DefaultActions are the actions of a new host file.
var DefaultActions = []string{schema.ActionDeleteTree, schema.ActionDeleteContents, schema.ActionDeleteGlob, schema.ActionGoCacheTrim}

// File is the text form of ~/.towertail/cleanup.yaml.
type File struct {
	Enabled bool `yaml:"enabled"`
	// StopEnabled lets a pinned key sign stops of processes. Enabled is
	// for cleanup only.
	StopEnabled bool `yaml:"stop_enabled"`
	// NodeID is set by cleanup trust.
	NodeID       string         `yaml:"node_id"`
	Approvers    []FileApprover `yaml:"approvers"`
	MinApprovers int            `yaml:"min_approvers"`
	Allow        []string       `yaml:"allow"`
	Actions      []string       `yaml:"actions"`
	// MaxBytesPerOrder is a size, for example 100GB.
	MaxBytesPerOrder string `yaml:"max_bytes_per_order"`
}

// FileApprover is one pinned key in the host file.
type FileApprover struct {
	Name string `yaml:"name"`
	// Key is base64 of the SPKI DER.
	Key         string `yaml:"key"`
	Fingerprint string `yaml:"fingerprint"`
	// CredentialID is base64url.
	CredentialID string   `yaml:"credential_id"`
	RPID         string   `yaml:"rp_id"`
	Origins      []string `yaml:"origins"`
}

// Policy is a checked host file.
type Policy struct {
	Enabled          bool
	StopEnabled      bool
	NodeID           string
	Keys             []cleanup.Key
	MinApprovers     int
	Allow            []string
	Actions          []string
	MaxBytesPerOrder int64
}

// LoadPolicy reads and checks the host file. home expands "~".
func LoadPolicy(path, home string, euid int, never NeverList) (Policy, error) {
	f, err := ReadFile(path, euid)
	if err != nil {
		return Policy{}, err
	}
	return f.Policy(home, never)
}

// ReadFile reads the host file. It refuses a symlink, a file of another
// owner, a mode wider than 0600, and a folder that others can write.
func ReadFile(path string, euid int) (File, error) {
	var f File
	raw, err := readSafe(path, euid)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return f, ErrNoPolicy
	case err != nil:
		return f, fmt.Errorf("%w: %v", ErrPolicyPerm, err)
	case len(raw) > maxFileBytes:
		return f, fmt.Errorf("%w: the file is larger than 1 MiB", ErrPolicyBad)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return f, fmt.Errorf("%w: the file is empty", ErrPolicyBad)
		}
		return f, fmt.Errorf("%w: %v", ErrPolicyBad, err)
	}
	return f, nil
}

// readSafe reads a file that only euid can change, with the checks of
// ReadFile. It reads at most 1 byte more than maxFileBytes.
func readSafe(path string, euid int) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if err := safeEntry(fi, euid, false); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	dir := filepath.Dir(path)
	di, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if err := safeEntry(di, euid, true); err != nil {
		return nil, fmt.Errorf("%s: %v", dir, err)
	}
	fh, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	// The file must be the one that Lstat saw.
	oi, err := fh.Stat()
	if err != nil || !os.SameFile(fi, oi) {
		return nil, errors.New("the file changed")
	}
	return io.ReadAll(io.LimitReader(fh, maxFileBytes+1))
}

// writeSafe replaces path with b, in mode 0600, through a temp file in
// the same folder.
func writeSafe(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cleanup-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// safeEntry checks the type, the owner and the mode of a host file or
// its folder.
func safeEntry(fi fs.FileInfo, euid int, dir bool) error {
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return errors.New("is a symlink")
	case dir && !fi.IsDir():
		return errors.New("is not a folder")
	case !dir && !fi.Mode().IsRegular():
		return errors.New("is not a regular file")
	}
	uid, ok := fileOwner(fi)
	if !ok || uid != euid {
		return fmt.Errorf("the owner is not uid %d", euid)
	}
	perm := fi.Mode().Perm()
	if dir && perm&0o022 != 0 {
		return fmt.Errorf("mode %#o: others can write", perm)
	}
	if !dir && perm&^0o600 != 0 {
		return fmt.Errorf("mode %#o is wider than 0600", perm)
	}
	return nil
}

// Policy checks the values of f. home expands "~".
func (f File) Policy(home string, never NeverList) (Policy, error) {
	bad := func(format string, a ...any) (Policy, error) {
		return Policy{}, fmt.Errorf("%w: %s", ErrPolicyBad, fmt.Sprintf(format, a...))
	}
	p := Policy{Enabled: f.Enabled, StopEnabled: f.StopEnabled, NodeID: strings.TrimSpace(f.NodeID), MinApprovers: f.MinApprovers}
	if p.MinApprovers < 0 {
		return bad("min_approvers must be 1 or more")
	}
	p.MinApprovers = max(p.MinApprovers, 1)
	for i, a := range f.Approvers {
		k, err := a.Parse()
		if err != nil {
			return bad("approvers[%d] (%s): %v", i, a.Name, err)
		}
		if slices.ContainsFunc(p.Keys, func(o cleanup.Key) bool { return o.Fingerprint == k.Fingerprint }) {
			return bad("approvers[%d] (%s): the key is there two times", i, a.Name)
		}
		p.Keys = append(p.Keys, k)
	}
	for i, raw := range f.Allow {
		root, err := expandRoot(raw, home)
		if err != nil {
			return bad("allow[%d] %q: %v", i, raw, err)
		}
		if never.Blocks(root) {
			return bad("allow[%d] %q is on the never list", i, raw)
		}
		if real, err := filepath.EvalSymlinks(root); err == nil && never.Blocks(real) {
			return bad("allow[%d] %q goes to %s, which is on the never list", i, raw, real)
		}
		if !slices.Contains(p.Allow, root) {
			p.Allow = append(p.Allow, root)
		}
	}
	for i, a := range f.Actions {
		if _, ok := schema.KnownActions[a]; !ok {
			return bad("actions[%d] %q is not a known action", i, a)
		}
		if !slices.Contains(p.Actions, a) {
			p.Actions = append(p.Actions, a)
		}
	}
	if strings.TrimSpace(f.MaxBytesPerOrder) == "" {
		return bad("max_bytes_per_order is not set")
	}
	n, err := scan.ParseSize(f.MaxBytesPerOrder)
	if err != nil || n <= 0 {
		return bad("max_bytes_per_order %q is not a size", f.MaxBytesPerOrder)
	}
	p.MaxBytesPerOrder = n
	return p, nil
}

// Parse checks the approver and gives its key.
func (a FileApprover) Parse() (cleanup.Key, error) {
	if HasControl(a.Name) {
		return cleanup.Key{}, errors.New("the key name has control characters")
	}
	spki, err := base64.StdEncoding.DecodeString(strings.TrimSpace(a.Key))
	if err != nil {
		return cleanup.Key{}, fmt.Errorf("key: %v", err)
	}
	if fp := cleanup.Fingerprint(spki); a.Fingerprint != fp {
		return cleanup.Key{}, fmt.Errorf("the fingerprint %q is not the fingerprint of the key (%s)", a.Fingerprint, fp)
	}
	cred, err := base64.RawURLEncoding.Strict().DecodeString(a.CredentialID)
	if err != nil || len(cred) == 0 {
		return cleanup.Key{}, errors.New("credential_id must be base64url")
	}
	if a.RPID == "" {
		return cleanup.Key{}, errors.New("rp_id is not set")
	}
	if len(a.Origins) == 0 {
		return cleanup.Key{}, errors.New("origins is empty")
	}
	for _, o := range a.Origins {
		if err := checkOrigin(o); err != nil {
			return cleanup.Key{}, err
		}
	}
	return cleanup.ParseKey(a.Name, cred, spki, a.RPID, a.Origins)
}

// checkOrigin allows https origins, and http only for localhost.
func checkOrigin(o string) error {
	u, err := url.Parse(o)
	if err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
		return fmt.Errorf("origin %q is not scheme://host[:port]", o)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"):
	default:
		return fmt.Errorf("origin %q must use https", o)
	}
	return nil
}

// expandRoot expands "~", and gives a clean absolute path.
func expandRoot(raw, home string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home == "" {
			return "", errors.New("no home folder")
		}
		p = home + p[1:]
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("the path is not absolute")
	}
	return filepath.Clean(p), nil
}

// Root returns the longest allow root that holds path.
func (p Policy) Root(path string) (string, bool) {
	path = filepath.Clean(path)
	best := ""
	for _, r := range p.Allow {
		if within(filepath.ToSlash(path), filepath.ToSlash(r)) && len(r) > len(best) {
			best = r
		}
	}
	return best, best != ""
}

// AllowsAction is true when the host file allows the action.
func (p Policy) AllowsAction(a string) bool { return slices.Contains(p.Actions, a) }

// Report gives the policy for the server. loadErr is the error of
// LoadPolicy.
func (p Policy) Report(goos string, euid int, loadErr error) schema.CleanupPolicyReport {
	r := schema.CleanupPolicyReport{
		V: schema.CleanupReportVersion, Enabled: p.Enabled && loadErr == nil, OS: goos, RunsAsRoot: euid == 0,
		StopEnabled: p.StopEnabled && loadErr == nil,
		Allow:       []string{}, Actions: []string{}, Approvers: []schema.CleanupApproverInfo{},
	}
	if loadErr != nil {
		r.Error = loadErr.Error()
		return r
	}
	r.Allow = append(r.Allow, p.Allow...)
	r.Actions = append(r.Actions, p.Actions...)
	sort.Strings(r.Actions)
	r.MaxBytesPerOrder = p.MaxBytesPerOrder
	r.MinApprovers = p.MinApprovers
	for _, k := range p.Keys {
		r.Approvers = append(r.Approvers, schema.CleanupApproverInfo{Name: k.Name, Fingerprint: k.Fingerprint})
	}
	return r
}

// fileHeader is the comment at the top of the host file.
const fileHeader = `# Towertail cleanup host file. The sampler deletes nothing without an
# order that a pinned approver key signed (WebAuthn, user verification).
#
# enabled:              false turns cleanup off.
# stop_enabled:         true lets an approver stop a process from the web
#                       with a passkey. One signature stops one process or
#                       one tree. The host accepts 5 stops in one hour.
# node_id:              the node of this host. "cleanup trust" sets it.
# approvers:            pinned keys. Add them only with "cleanup trust".
# min_approvers:        number of different keys that must sign an order.
# allow:                folders where cleanup can delete. The built-in
#                       never list wins ("cleanup status" shows it).
# actions:              known actions that orders can use.
# max_bytes_per_order:  largest order, for example 100GB.
#
# Keep the mode 0600. The sampler refuses a file that others can read.
`

// Marshal gives the text of f, with the header comment.
func (f File) Marshal() ([]byte, error) {
	if f.Approvers == nil {
		f.Approvers = []FileApprover{}
	}
	if f.Allow == nil {
		f.Allow = []string{}
	}
	if f.Actions == nil {
		f.Actions = []string{}
	}
	var buf bytes.Buffer
	buf.WriteString(fileHeader)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(f); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Write replaces the host file at path with mode 0600.
func (f File) Write(path string) error {
	b, err := f.Marshal()
	if err != nil {
		return err
	}
	return writeSafe(path, b)
}

// NewFile is a new host file: cleanup off, stops off, no keys and no
// allow roots.
func NewFile() File {
	return File{MinApprovers: 1, Actions: DefaultActions, MaxBytesPerOrder: "50GB"}
}

// Pin adds the approver, in the place of one with the same key. A node id
// that is not empty replaces the node of the file.
func (f *File) Pin(a FileApprover, nodeID string) {
	f.Approvers = slices.DeleteFunc(f.Approvers, func(o FileApprover) bool { return o.Fingerprint == a.Fingerprint })
	f.Approvers = append(f.Approvers, a)
	if nodeID != "" {
		f.NodeID = nodeID
	}
}

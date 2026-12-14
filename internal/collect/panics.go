package collect

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// PanicReportDir is the folder of the kernel panic reports on macOS.
const PanicReportDir = "/Library/Logs/DiagnosticReports"

const (
	panicBugType    = "210"
	panicWindow     = 7 * 24 * time.Hour
	panicFileAge    = 8 * 24 * time.Hour
	panicMax        = 5
	panicMessageMax = 200
	panicCacheV     = 1
)

var (
	errNotPanic      = errors.New("not a kernel panic report")
	errNoPanicString = errors.New("no panic string")
)

var (
	panicCalendarRe = regexp.MustCompile(`Calendar:\s+0x([0-9a-fA-F]+)\s`)
	panicBootRe     = regexp.MustCompile(`Boot\s*:\s+0x([0-9a-fA-F]+)\s`)
)

// panicEntry is the cached result of one report file.
type panicEntry struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	// Report is nil for a file that is not a panic report or that cannot
	// be parsed.
	Report *schema.PanicReport `json:"report,omitempty"`
}

// PanicReports reads the kernel panic reports of a folder. It parses a
// file one time: the cache holds the result by file name and size.
type PanicReports struct {
	dir string
	now func() time.Time

	mu    sync.Mutex
	cache map[string]panicEntry
}

// NewPanicReports returns a reader of the reports in dir. A nil now uses
// the clock.
func NewPanicReports(dir string, now func() time.Time) *PanicReports {
	if now == nil {
		now = time.Now
	}
	return &PanicReports{dir: dir, now: now, cache: map[string]panicEntry{}}
}

// Collect lists the reports that changed in the last 8 days and keeps the
// panics of the last 7 days. A folder that cannot be read gives
// CrashInfo.Error and no error line.
func (p *PanicReports) Collect(_ context.Context) (schema.CrashInfo, []string) {
	now := p.now()
	ents, err := os.ReadDir(p.dir)
	if err != nil {
		return schema.CrashInfo{Error: panicDirError(err)}, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var (
		errs  []string
		found []schema.PanicReport
		seen  = map[string]panicEntry{}
	)
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".panic") {
			continue
		}
		fi, err := e.Info()
		if err != nil || now.Sub(fi.ModTime()) > panicFileAge {
			continue
		}
		ent, ok := p.cache[name]
		if !ok || ent.Size != fi.Size() {
			ent = panicEntry{Name: name, Size: fi.Size()}
			rep, err := parsePanicFile(filepath.Join(p.dir, name))
			switch {
			case err == nil:
				rep.File = name
				ent.Report = &rep
			case errors.Is(err, errNotPanic):
			case errors.Is(err, fs.ErrPermission), errors.Is(err, fs.ErrNotExist):
				// Try again at the next run.
				errs = append(errs, "panics: "+name+": "+panicDirError(err))
				continue
			default:
				errs = append(errs, "panics: "+name+": "+err.Error())
			}
		}
		seen[name] = ent
		if ent.Report != nil {
			found = append(found, *ent.Report)
		}
	}
	p.cache = seen

	info := schema.CrashInfo{}
	for _, r := range found {
		if t, err := time.Parse(time.RFC3339, r.TS); err == nil && now.Sub(t) <= panicWindow {
			info.Panics7d++
			info.Panics = append(info.Panics, r)
		}
	}
	sort.SliceStable(info.Panics, func(i, j int) bool { return info.Panics[i].TS > info.Panics[j].TS })
	if len(info.Panics) > panicMax {
		info.Panics = info.Panics[:panicMax]
	}
	return info, errs
}

func panicDirError(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.Is(err, fs.ErrNotExist):
		return "not found"
	}
	return "read failed"
}

func parsePanicFile(path string) (schema.PanicReport, error) {
	f, err := os.Open(path)
	if err != nil {
		return schema.PanicReport{}, err
	}
	defer f.Close()
	return parsePanic(f)
}

// panicHeader is the first line of a report.
type panicHeader struct {
	BugType   string `json:"bug_type"`
	Timestamp string `json:"timestamp"`
	OSVersion string `json:"os_version"`
	Incident  string `json:"incident_id"`
}

// parsePanic reads one report: a JSON header line, then one JSON object
// with panicString. It does not keep the rest of the object.
func parsePanic(r io.Reader) (schema.PanicReport, error) {
	br := bufio.NewReader(r)
	line, err := br.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return schema.PanicReport{}, err
	}
	var h panicHeader
	if err := json.Unmarshal(line, &h); err != nil {
		return schema.PanicReport{}, errNotPanic
	}
	if h.BugType != panicBugType {
		return schema.PanicReport{}, errNotPanic
	}
	var body struct {
		PanicString string `json:"panicString"`
		Incident    string `json:"incident"`
	}
	if err := json.NewDecoder(br).Decode(&body); err != nil {
		return schema.PanicReport{}, fmt.Errorf("panic report: %w", err)
	}
	if body.PanicString == "" {
		return schema.PanicReport{}, errNoPanicString
	}
	rep := schema.PanicReport{
		Message:   panicMessage(body.PanicString),
		Kext:      panicKext(body.PanicString),
		OSVersion: h.OSVersion,
		Incident:  h.Incident,
	}
	if rep.Incident == "" {
		rep.Incident = body.Incident
	}
	cal, calOK := panicEpoch(panicCalendarRe, body.PanicString)
	switch {
	case calOK:
		rep.TS = schema.FormatTS(time.Unix(cal, 0))
		if boot, ok := panicEpoch(panicBootRe, body.PanicString); ok && cal > boot {
			rep.UptimeS = cal - boot
		}
	default:
		// The header time is the boot after the panic, not the panic.
		t, err := time.Parse("2006-01-02 15:04:05.00 -0700", h.Timestamp)
		if err != nil {
			return schema.PanicReport{}, fmt.Errorf("panic report: no time")
		}
		rep.TS = schema.FormatTS(t)
	}
	return rep, nil
}

func panicEpoch(re *regexp.Regexp, s string) (int64, bool) {
	m := re.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseInt(m[1], 16, 64)
	return v, err == nil && v > 0
}

// panicMessage returns the text of the first line of the panic string
// without the cpu prefix and without the quotes around the reason.
func panicMessage(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	if rest, ok := strings.CutPrefix(line, "panic("); ok {
		if _, after, ok := strings.Cut(rest, "): "); ok {
			line = after
		}
	}
	if rest, ok := strings.CutPrefix(line, `"`); ok {
		if i := strings.LastIndex(rest, `"`); i >= 0 {
			line = rest[:i] + rest[i+1:]
		}
	}
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > panicMessageMax {
		line = string(r[:panicMessageMax])
	}
	return line
}

// panicKext returns the first kext of the backtrace, without version.
func panicKext(s string) string {
	_, after, ok := strings.Cut(s, "Kernel Extensions in backtrace:\n")
	if !ok {
		return ""
	}
	line, _, _ := strings.Cut(after, "\n")
	line = strings.TrimSpace(line)
	if i := strings.IndexAny(line, "(["); i >= 0 {
		line = line[:i]
	}
	return line
}

type panicsFile struct {
	V       int          `json:"v"`
	Entries []panicEntry `json:"entries"`
}

// Save writes the cache for the next --once run.
func (p *PanicReports) Save(w io.Writer) error {
	p.mu.Lock()
	f := panicsFile{V: panicCacheV}
	for _, e := range p.cache {
		f.Entries = append(f.Entries, e)
	}
	p.mu.Unlock()
	sort.Slice(f.Entries, func(i, j int) bool { return f.Entries[i].Name < f.Entries[j].Name })
	return json.NewEncoder(w).Encode(f)
}

// Load reads the cache of Save. A cache of another version gives no entries.
func (p *PanicReports) Load(r io.Reader) error {
	var f panicsFile
	if err := json.NewDecoder(r).Decode(&f); err != nil {
		return fmt.Errorf("panics cache: %w", err)
	}
	if f.V != panicCacheV {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range f.Entries {
		p.cache[e.Name] = e
	}
	return nil
}

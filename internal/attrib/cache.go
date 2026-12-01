package attrib

import (
	"encoding/json"
	"fmt"
	"io"
	"time"
)

const (
	cacheVersion = 1
	cacheMaxAge  = 24 * time.Hour
)

type cacheFile struct {
	V       int          `json:"v"`
	Entries []cacheEntry `json:"entries"`
}

type cacheEntry struct {
	PID    int32        `json:"pid"`
	Start  int64        `json:"start_ms"`
	At     time.Time    `json:"at"`
	Failed bool         `json:"failed,omitempty"`
	Agent  cacheAgent   `json:"agent"`
	Layers []cacheLayer `json:"layers,omitempty"`
}

type cacheAgent struct {
	Kind      string `json:"kind"`
	Headless  bool   `json:"headless,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Title     string `json:"title,omitempty"`
	Status    string `json:"status,omitempty"`
	Version   string `json:"version,omitempty"`
	Model     string `json:"model,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	Ref       string `json:"ref,omitempty"`
}

type cacheLayer struct {
	Kind  string            `json:"kind"`
	PID   int32             `json:"pid"`
	Start int64             `json:"start_ms"`
	Ctx   map[string]string `json:"ctx,omitempty"`
}

// SaveCache writes the detail cache as JSON. It writes no env value and
// no argv.
func (t *Attributor) SaveCache(w io.Writer) error {
	f := cacheFile{V: cacheVersion, Entries: []cacheEntry{}}
	t.mu.Lock()
	for k, e := range t.cache {
		if e.at.IsZero() {
			continue
		}
		a := e.agent
		ce := cacheEntry{
			PID: k.pid, Start: k.start, At: e.at, Failed: e.failed,
			Agent: cacheAgent{
				Kind: a.Kind, Headless: a.Headless, SessionID: a.SessionID, Title: a.Title,
				Status: a.Status, Version: a.Version, Model: a.Model, Cwd: a.Cwd, Ref: a.Ref,
			},
		}
		for _, l := range e.layers {
			ce.Layers = append(ce.Layers, cacheLayer{Kind: l.Kind, PID: l.PID, Start: l.StartMS, Ctx: l.Ctx})
		}
		f.Entries = append(f.Entries, ce)
	}
	t.mu.Unlock()
	return json.NewEncoder(w).Encode(f)
}

// LoadCache reads a cache that SaveCache wrote. It drops the entries that
// are older than 24 h. A bad file gives an empty cache and an error.
func (t *Attributor) LoadCache(r io.Reader) error {
	cache := map[procKey]*entry{}
	err := func() error {
		var f cacheFile
		if err := json.NewDecoder(r).Decode(&f); err != nil {
			return err
		}
		if f.V != cacheVersion {
			return fmt.Errorf("agent cache: version %d, want %d", f.V, cacheVersion)
		}
		now := t.opts.Now()
		for _, ce := range f.Entries {
			if now.Sub(ce.At) > cacheMaxAge {
				continue
			}
			a := ce.Agent
			e := &entry{at: ce.At, failed: ce.Failed, agent: Agent{
				Kind: a.Kind, PID: ce.PID, StartMS: ce.Start, Headless: a.Headless,
				SessionID: a.SessionID, Title: a.Title, Status: a.Status, Version: a.Version,
				Model: a.Model, Cwd: a.Cwd, Ref: a.Ref,
			}}
			for _, l := range ce.Layers {
				e.layers = append(e.layers, Layer{Kind: l.Kind, PID: l.PID, StartMS: l.Start, Ctx: l.Ctx})
			}
			cache[procKey{ce.PID, ce.Start}] = e
		}
		return nil
	}()
	if err != nil {
		cache = map[procKey]*entry{}
	}
	t.mu.Lock()
	t.cache = cache
	t.mu.Unlock()
	return err
}

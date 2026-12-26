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
	PID    int32     `json:"pid"`
	Start  int64     `json:"start_ms"`
	At     time.Time `json:"at"`
	Agent  Agent     `json:"agent"`
	Layers []Layer   `json:"layers,omitempty"`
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
		f.Entries = append(f.Entries, cacheEntry{PID: k.pid, Start: k.start, At: e.at, Agent: e.agent, Layers: e.layers})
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
			ce.Agent.PID, ce.Agent.StartMS = ce.PID, ce.Start
			cache[procKey{ce.PID, ce.Start}] = &entry{at: ce.At, agent: ce.Agent, layers: ce.Layers}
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

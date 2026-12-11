package cleanup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	// ErrReplay means that the order id or the nonce was used before.
	ErrReplay = errors.New("the order or its nonce was used before")
	// ErrCounter means that the signature counter of a key did not go up.
	ErrCounter = errors.New("the signature counter did not go up: the key can be a copy")
)

// keepUsed is how long a used nonce stays after its expiry. It covers a
// clock that goes back.
const keepUsed = 24 * time.Hour

// State holds the used order ids and nonces and the last signature
// counter of each key. It is cleanup.state.json, mode 0600.
type State struct {
	mu   sync.Mutex
	path string
	// Nonces and Orders map to the expiry in Unix seconds.
	Nonces map[string]int64 `json:"nonces"`
	Orders map[string]int64 `json:"orders"`
	// Counters maps a credential id (base64url) to its last counter.
	Counters map[string]uint32 `json:"counters"`
}

// LoadState reads the state file. No file gives an empty state. A bad
// file is an error, so that cleanup stops and a replay cannot pass.
func LoadState(path string) (*State, error) {
	s := &State{path: path}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, s); err != nil {
			return nil, fmt.Errorf("cleanup state %s: %w", path, err)
		}
	}
	if s.Nonces == nil {
		s.Nonces = map[string]int64{}
	}
	if s.Orders == nil {
		s.Orders = map[string]int64{}
	}
	if s.Counters == nil {
		s.Counters = map[string]uint32{}
	}
	return s, nil
}

// Use marks the order id and the nonce as used and stores the counters,
// then saves the file. It refuses a used id or nonce (ErrReplay), and a
// counter that is not 0 and not more than the last one (ErrCounter).
// Nothing changes on an error.
func (s *State) Use(orderID, nonce string, expires int64, now time.Time, counters map[string]uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := now.Add(-keepUsed).Unix()
	for k, exp := range s.Nonces {
		if exp < cut {
			delete(s.Nonces, k)
		}
	}
	for k, exp := range s.Orders {
		if exp < cut {
			delete(s.Orders, k)
		}
	}
	if _, ok := s.Orders[orderID]; ok {
		return ErrReplay
	}
	if _, ok := s.Nonces[nonce]; ok {
		return ErrReplay
	}
	for cred, n := range counters {
		if last := s.Counters[cred]; (n != 0 || last != 0) && n <= last {
			return ErrCounter
		}
	}
	s.Orders[orderID] = expires
	s.Nonces[nonce] = expires
	for cred, n := range counters {
		s.Counters[cred] = n
	}
	if err := s.save(); err != nil {
		// The order does not run, so its nonce stays free.
		delete(s.Orders, orderID)
		delete(s.Nonces, nonce)
		return err
	}
	return nil
}

func (s *State) save() error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cleanup-state-*")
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
	return os.Rename(tmp.Name(), s.path)
}

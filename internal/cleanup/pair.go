package cleanup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// ErrNoPending means that no pairing is open.
var ErrNoPending = errors.New("no pairing is open: run cleanup pair start")

// Pending is an open pairing and, after the approver answers, its key. It
// is cleanup.pair.json, mode 0600. It pins nothing.
type Pending struct {
	PairingID string                  `json:"pairing_id"`
	ExpiresTS string                  `json:"expires_ts"`
	Key       *schema.CleanupTrustKey `json:"key,omitempty"`
}

// LoadPending reads the file with the checks of the host file.
func LoadPending(path string, euid int) (Pending, error) {
	var p Pending
	raw, err := readSafe(path, euid)
	if errors.Is(err, fs.ErrNotExist) {
		return p, ErrNoPending
	}
	if err == nil {
		err = json.Unmarshal(raw, &p)
	}
	if err != nil {
		return p, fmt.Errorf("the pairing file is bad: %w", err)
	}
	return p, nil
}

// Expired tells if the pairing ended. A bad time counts as ended.
func (p Pending) Expired(now time.Time) bool {
	t, err := time.Parse(time.RFC3339, p.ExpiresTS)
	return err != nil || !now.Before(t)
}

// Save writes the file.
func (p Pending) Save(path string) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return writeSafe(path, b)
}

// RemovePending removes the file. No file is fine.
func RemovePending(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

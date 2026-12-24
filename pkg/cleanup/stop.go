package cleanup

import (
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// StopTag is the first value of the stop form.
const StopTag = "towertail-stop-order-v1"

// MaxStopTTL is the longest time from issued_ts to expires_ts of a stop.
const MaxStopTTL = 2 * time.Minute

// Stop writes StopTag, v, id, node_id, machine_id, pid, start_ts, tree
// ("1" or "0"), issued_ts, expires_ts and nonce.
func (e *Encoder) Stop(o schema.StopOrder) {
	var tree int64
	if o.Tree {
		tree = 1
	}
	e.String(StopTag)
	e.Int(int64(o.V))
	e.String(o.ID)
	e.String(o.NodeID)
	e.String(o.MachineID)
	e.Int(int64(o.PID))
	e.String(o.StartTS)
	e.Int(tree)
	e.Int(o.IssuedTS)
	e.Int(o.ExpiresTS)
	e.String(o.Nonce)
}

// StopHash returns the SHA-256 of the stop form. It is the WebAuthn
// challenge of the stop.
func StopHash(o schema.StopOrder) [32]byte {
	var e Encoder
	e.Stop(o)
	return e.Sum()
}

// VerifyStop checks the one approval of a stop and returns its key.
func VerifyStop(o schema.StopOrder, a schema.CleanupApproval, keys []Key) (Key, error) {
	signed, err := verifyApprovals(StopHash(o), []schema.CleanupApproval{a}, keys, 1)
	if err != nil {
		return Key{}, err
	}
	return signed[0], nil
}

package cleanup

import (
	"sort"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// OrderTag is the first value of the order form.
const OrderTag = "towertail-cleanup-order-v1"

const (
	// MaxOrderTTL is the longest time from issued_ts to expires_ts.
	MaxOrderTTL = 15 * time.Minute
	// ClockSkew is how far issued_ts can be after the clock of the host.
	ClockSkew = 2 * time.Minute
)

// Order writes OrderTag, v, id, plan_id, node_id, machine_id,
// issued_ts, expires_ts, nonce, plan_digest, the item count and each
// item, sorted by id (byte order).
func (e *Encoder) Order(o schema.CleanupOrder) {
	sorted := append([]schema.CleanupItem(nil), o.Items...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	e.String(OrderTag)
	e.Int(int64(o.V))
	e.String(o.ID)
	e.String(o.PlanID)
	e.String(o.NodeID)
	e.String(o.MachineID)
	e.Int(o.IssuedTS)
	e.Int(o.ExpiresTS)
	e.String(o.Nonce)
	e.String(o.PlanDigest)
	e.Int(int64(len(sorted)))
	for _, it := range sorted {
		e.Item(it)
	}
}

// OrderHash returns the SHA-256 of the order form. It is the WebAuthn
// challenge of the order.
func OrderHash(o schema.CleanupOrder) [32]byte {
	var e Encoder
	e.Order(o)
	return e.Sum()
}

// Package cleanup holds the canonical byte form of a cleanup plan. Go,
// Swift and TypeScript make the same bytes, so the form is a list of
// netstrings, not JSON. It uses only the standard library.
package cleanup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"

	"github.com/towertail/sampler/pkg/schema"
)

// PlanTag is the first value of the plan form.
const PlanTag = "towertail-cleanup-plan-v1"

// Encoder writes values as netstrings: "<decimal byte length>:<bytes>,".
type Encoder struct {
	buf bytes.Buffer
}

// String writes the UTF-8 bytes of s.
func (e *Encoder) String(s string) {
	e.buf.WriteString(strconv.Itoa(len(s)))
	e.buf.WriteByte(':')
	e.buf.WriteString(s)
	e.buf.WriteByte(',')
}

// Int writes v in decimal, with "-" for a negative value.
func (e *Encoder) Int(v int64) { e.String(strconv.FormatInt(v, 10)) }

// Uint writes v in decimal.
func (e *Encoder) Uint(v uint64) { e.String(strconv.FormatUint(v, 10)) }

// Bytes returns the bytes written so far.
func (e *Encoder) Bytes() []byte { return e.buf.Bytes() }

// Sum returns the SHA-256 of the bytes written so far.
func (e *Encoder) Sum() [32]byte { return sha256.Sum256(e.buf.Bytes()) }

// Item writes id, action, path, glob, bytes, fp.dev, fp.ino, fp.kind,
// fp.size, fp.mtime, the number of params, then each param name and
// value, sorted by name.
func (e *Encoder) Item(it schema.CleanupItem) {
	e.String(it.ID)
	e.String(it.Action)
	e.String(it.Path)
	e.String(it.Glob)
	e.Int(it.Bytes)
	e.Uint(it.FP.Dev)
	e.Uint(it.FP.Ino)
	e.String(it.FP.Kind)
	e.Int(it.FP.Size)
	e.Int(it.FP.Mtime)
	names := make([]string, 0, len(it.Params))
	for k := range it.Params {
		names = append(names, k)
	}
	sort.Strings(names)
	e.Int(int64(len(names)))
	for _, k := range names {
		e.String(k)
		e.Int(it.Params[k])
	}
}

// Plan writes PlanTag, the node id, the job id, the item count and each
// item, sorted by id (byte order). The ids are the lowercase UUID text.
func (e *Encoder) Plan(nodeID, jobID string, items []schema.CleanupItem) {
	sorted := append([]schema.CleanupItem(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	e.String(PlanTag)
	e.String(nodeID)
	e.String(jobID)
	e.Int(int64(len(sorted)))
	for _, it := range sorted {
		e.Item(it)
	}
}

// PlanDigest returns the lowercase hex SHA-256 of the plan form.
func PlanDigest(nodeID, jobID string, items []schema.CleanupItem) string {
	var e Encoder
	e.Plan(nodeID, jobID, items)
	sum := e.Sum()
	return hex.EncodeToString(sum[:])
}

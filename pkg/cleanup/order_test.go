package cleanup

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/towertail/sampler/pkg/schema"
)

const orderVectorsPath = "../../testdata/cleanup-order-v1.json"

type orderVectorFile struct {
	Version int           `json:"version"`
	Form    string        `json:"form"`
	Vectors []orderVector `json:"vectors"`
}

type orderVector struct {
	Name  string              `json:"name"`
	Order schema.CleanupOrder `json:"order"`
	// CanonicalHex is the hex of the bytes that the hash is of.
	CanonicalHex string `json:"canonical_hex"`
	// Hash is the lowercase hex of OrderHash. The WebAuthn challenge is
	// the 32 bytes, so clientDataJSON.challenge is their base64url.
	Hash      string `json:"hash"`
	Challenge string `json:"challenge"`
}

func baseOrder() schema.CleanupOrder {
	return schema.CleanupOrder{
		V: schema.CleanupOrderVersion, ID: "0b9f6c1e-2d3a-4b5c-8d7e-1f2a3b4c5d6e", PlanID: "3c4d5e6f-7a8b-4c9d-8e0f-1a2b3c4d5e6f",
		NodeID: node, MachineID: "4C4C4544-0042-3510-8051-C2C04F4E4D32",
		IssuedTS: 1790000000, ExpiresTS: 1790000900, Nonce: "q83vEjRWeJCrze8SNFZ4kA",
		PlanDigest: "f5a59d33c1dfa86250c5e904f164e007beaceaa98543b02723949a02e461f3ae",
		Items:      []schema.CleanupItem{},
	}
}

func orderVectorInputs() []orderVector {
	one := baseOrder()
	one.Items = vectorInputs()[1].Items
	mixed := baseOrder()
	mixed.Items = vectorInputs()[2].Items
	odd := baseOrder()
	odd.Items = vectorInputs()[3].Items
	return []orderVector{
		{Name: "no items", Order: baseOrder()},
		{Name: "one folder", Order: one},
		{Name: "glob, tool with params, and items out of order", Order: mixed},
		{Name: "path with separators, newline and UTF-8", Order: odd},
	}
}

func (v *orderVector) compute() {
	var e Encoder
	e.Order(v.Order)
	v.CanonicalHex = hex.EncodeToString(e.Bytes())
	h := OrderHash(v.Order)
	v.Hash = hex.EncodeToString(h[:])
	v.Challenge = b64url(h[:])
}

func TestOrderHashVectors(t *testing.T) {
	if *update {
		f := orderVectorFile{
			Version: 1,
			Form: "SHA-256 over netstrings, as in cleanup-digest-v1.json. Order: tag towertail-cleanup-order-v1, v, id, plan_id, node_id, machine_id, issued_ts, expires_ts, nonce, plan_digest, item count, " +
				"then each item sorted by id (byte order) in the item form of cleanup-digest-v1.json. The WebAuthn challenge is the 32 hash bytes; clientDataJSON.challenge is their base64url with no padding.",
		}
		for _, v := range orderVectorInputs() {
			v.compute()
			f.Vectors = append(f.Vectors, v)
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(f); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(orderVectorsPath, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(orderVectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var f orderVectorFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		t.Fatal(err)
	}
	if f.Version != 1 || len(f.Vectors) != len(orderVectorInputs()) {
		t.Fatalf("version %d, %d vectors; run go test ./pkg/cleanup -update", f.Version, len(f.Vectors))
	}
	for _, want := range f.Vectors {
		got := want
		got.compute()
		if got.CanonicalHex != want.CanonicalHex || got.Hash != want.Hash || got.Challenge != want.Challenge {
			t.Errorf("%s: hash %s, want %s", want.Name, got.Hash, want.Hash)
		}
	}
}

func TestOrderHashChangesOnField(t *testing.T) {
	base := baseOrder()
	base.Items = []schema.CleanupItem{{ID: "a/1", Action: schema.ActionDeleteTree, Path: "/x", Bytes: 10, FP: fp(5)}}
	want := OrderHash(base)
	changes := map[string]func(*schema.CleanupOrder){
		"v":           func(o *schema.CleanupOrder) { o.V = 2 },
		"id":          func(o *schema.CleanupOrder) { o.ID = "x" },
		"plan_id":     func(o *schema.CleanupOrder) { o.PlanID = "x" },
		"node_id":     func(o *schema.CleanupOrder) { o.NodeID = "x" },
		"machine_id":  func(o *schema.CleanupOrder) { o.MachineID = "x" },
		"issued_ts":   func(o *schema.CleanupOrder) { o.IssuedTS++ },
		"expires_ts":  func(o *schema.CleanupOrder) { o.ExpiresTS++ },
		"nonce":       func(o *schema.CleanupOrder) { o.Nonce = "AAAAAAAAAAAAAAAAAAAAAA" },
		"plan_digest": func(o *schema.CleanupOrder) { o.PlanDigest = "00" },
		"item path": func(o *schema.CleanupOrder) {
			o.Items = []schema.CleanupItem{{ID: "a/1", Action: schema.ActionDeleteTree, Path: "/y", Bytes: 10, FP: fp(5)}}
		},
		"item fp": func(o *schema.CleanupOrder) {
			o.Items = []schema.CleanupItem{{ID: "a/1", Action: schema.ActionDeleteTree, Path: "/x", Bytes: 10, FP: fp(6)}}
		},
		"no items": func(o *schema.CleanupOrder) { o.Items = nil },
	}
	for name, change := range changes {
		o := base
		change(&o)
		if OrderHash(o) == want {
			t.Errorf("a change of %s gives the same hash", name)
		}
	}
	// The tag keeps an order hash apart from a plan digest.
	var e Encoder
	e.Plan(base.NodeID, base.PlanID, base.Items)
	if e.Sum() == want {
		t.Error("plan form equals order form")
	}
}

package cleanup

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/towertail/sampler/pkg/cleanup/cleanuptest"
	"github.com/towertail/sampler/pkg/schema"
)

const stopVectorsPath = "../../testdata/stop-order-v1.json"

type stopVectorFile struct {
	Version int          `json:"version"`
	Form    string       `json:"form"`
	Vectors []stopVector `json:"vectors"`
}

type stopVector struct {
	Name  string           `json:"name"`
	Order schema.StopOrder `json:"order"`
	// CanonicalHex is the hex of the bytes that the hash is of.
	CanonicalHex string `json:"canonical_hex"`
	Hash         string `json:"hash"`
	Challenge    string `json:"challenge"`
}

func baseStop() schema.StopOrder {
	return schema.StopOrder{
		V: schema.StopOrderVersion, ID: "0b9f6c1e-2d3a-4b5c-8d7e-1f2a3b4c5d6e", NodeID: node,
		MachineID: "4C4C4544-0042-3510-8051-C2C04F4E4D32", PID: 48213, StartTS: "2026-04-20T19:01:12.000Z",
		IssuedTS: 1790000000, ExpiresTS: 1790000120, Nonce: "q83vEjRWeJCrze8SNFZ4kA",
	}
}

func stopVectorInputs() []stopVector {
	tree := baseStop()
	tree.Tree = true
	odd := baseStop()
	odd.PID, odd.MachineID, odd.StartTS = 2147483647, "a,b:c\n“ünï”", "2026-12-31T23:59:59.999Z"
	return []stopVector{
		{Name: "one process", Order: baseStop()},
		{Name: "a tree", Order: tree},
		{Name: "largest pid, and separators, newline and UTF-8", Order: odd},
	}
}

func (v *stopVector) compute() {
	var e Encoder
	e.Stop(v.Order)
	v.CanonicalHex = hex.EncodeToString(e.Bytes())
	h := StopHash(v.Order)
	v.Hash = hex.EncodeToString(h[:])
	v.Challenge = b64url(h[:])
}

func TestStopHashVectors(t *testing.T) {
	if *update {
		f := stopVectorFile{
			Version: 1,
			Form: "SHA-256 over netstrings, as in cleanup-digest-v1.json. Order: tag towertail-stop-order-v1, v, id, node_id, machine_id, pid, start_ts, tree (1 or 0), " +
				"issued_ts, expires_ts, nonce. The WebAuthn challenge is the 32 hash bytes; clientDataJSON.challenge is their base64url with no padding.",
		}
		for _, v := range stopVectorInputs() {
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
		if err := os.WriteFile(stopVectorsPath, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(stopVectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var f stopVectorFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		t.Fatal(err)
	}
	if f.Version != 1 || len(f.Vectors) != len(stopVectorInputs()) {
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

func TestStopHashChangesOnField(t *testing.T) {
	want := StopHash(baseStop())
	changes := map[string]func(*schema.StopOrder){
		"v":          func(o *schema.StopOrder) { o.V = 2 },
		"id":         func(o *schema.StopOrder) { o.ID = "x" },
		"node_id":    func(o *schema.StopOrder) { o.NodeID = "x" },
		"machine_id": func(o *schema.StopOrder) { o.MachineID = "x" },
		"pid":        func(o *schema.StopOrder) { o.PID++ },
		"start_ts":   func(o *schema.StopOrder) { o.StartTS = "2026-04-20T19:01:12.001Z" },
		"tree":       func(o *schema.StopOrder) { o.Tree = true },
		"issued_ts":  func(o *schema.StopOrder) { o.IssuedTS++ },
		"expires_ts": func(o *schema.StopOrder) { o.ExpiresTS++ },
		"nonce":      func(o *schema.StopOrder) { o.Nonce = "AAAAAAAAAAAAAAAAAAAAAA" },
	}
	for name, change := range changes {
		o := baseStop()
		change(&o)
		if StopHash(o) == want {
			t.Errorf("a change of %s gives the same hash", name)
		}
	}
}

func testKey(t *testing.T) (*cleanuptest.Authenticator, Key) {
	t.Helper()
	a := cleanuptest.New("towertail.com", "https://app.towertail.com")
	k, err := ParseKey("test", a.CredID, a.SPKI(), a.RPID, []string{a.Origin})
	if err != nil {
		t.Fatal(err)
	}
	return a, k
}

func TestVerifyStop(t *testing.T) {
	a, k := testKey(t)
	o := baseStop()
	hash := StopHash(o)
	other := o
	other.PID++
	cases := []struct {
		name     string
		order    schema.StopOrder
		approval schema.CleanupApproval
		keys     []Key
		want     error
	}{
		{"good", o, a.Sign(hash[:]), []Key{k}, nil},
		{"order changed", other, a.Sign(hash[:]), []Key{k}, ErrChallenge},
		{"no pinned key", o, a.Sign(hash[:]), nil, ErrUnknownKey},
		{"no signature", o, schema.CleanupApproval{}, []Key{k}, ErrUnknownKey},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := VerifyStop(c.order, c.approval, c.keys)
			if !errors.Is(err, c.want) || (err == nil && got.Fingerprint != k.Fingerprint) {
				t.Errorf("key %q, err %v, want %v", got.Fingerprint, err, c.want)
			}
		})
	}
}

// A signature for one kind of order never passes as the other.
func TestVerifyStopRejectsCleanupSignature(t *testing.T) {
	a, k := testKey(t)
	hash := OrderHash(baseOrder())
	if _, err := VerifyStop(baseStop(), a.Sign(hash[:]), []Key{k}); !errors.Is(err, ErrChallenge) {
		t.Errorf("err = %v, want ErrChallenge", err)
	}
}

func TestVerifyOrderRejectsStopSignature(t *testing.T) {
	a, k := testKey(t)
	hash := StopHash(baseStop())
	if _, err := VerifyOrder(baseOrder(), []schema.CleanupApproval{a.Sign(hash[:])}, []Key{k}, 1); !errors.Is(err, ErrChallenge) {
		t.Errorf("err = %v, want ErrChallenge", err)
	}
}

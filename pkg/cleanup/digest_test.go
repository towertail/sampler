package cleanup

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"testing"

	"github.com/towertail/sampler/pkg/schema"
)

var update = flag.Bool("update", false, "write the vectors files in testdata")

// vectorFile is a shared test vectors file. The Mac and web tests read a
// copy of it.
type vectorFile[V any] struct {
	Version int    `json:"version"`
	Form    string `json:"form"`
	Vectors []V    `json:"vectors"`
}

// checkVectors computes each vector of the file again and compares it.
// With -update it writes the file from the inputs first.
func checkVectors[V any](t *testing.T, path, form string, inputs []V, compute func(*V)) {
	t.Helper()
	if *update {
		f := vectorFile[V]{Version: 1, Form: form}
		for _, v := range inputs {
			compute(&v)
			f.Vectors = append(f.Vectors, v)
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(f); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f vectorFile[V]
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		t.Fatal(err)
	}
	if f.Version != 1 || len(f.Vectors) != len(inputs) {
		t.Fatalf("version %d, %d vectors; run go test ./pkg/cleanup -update", f.Version, len(f.Vectors))
	}
	for _, want := range f.Vectors {
		got := want
		compute(&got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
}

type vector struct {
	Name   string               `json:"name"`
	NodeID string               `json:"node_id"`
	JobID  string               `json:"job_id"`
	Items  []schema.CleanupItem `json:"items"`
	// CanonicalHex is the hex of the bytes that the digest is of.
	CanonicalHex string `json:"canonical_hex"`
	Digest       string `json:"digest"`
}

const (
	node = "6f1c2a7e-4b8d-4c3e-9a51-0d2b7e9f13a4"
	job  = "b2e4d6f8-1a3c-4e5f-8a9b-0c1d2e3f4a5b"
)

func fp(ino uint64) schema.Fingerprint {
	return schema.Fingerprint{Dev: 16777230, Ino: ino, Kind: schema.FingerprintDir, Mtime: 1790000000}
}

// vectorInputs are the cases of the vectors file.
func vectorInputs() []vector {
	return []vector{
		{Name: "no items", NodeID: node, JobID: job, Items: []schema.CleanupItem{}},
		{Name: "one folder", NodeID: node, JobID: job, Items: []schema.CleanupItem{
			{ID: "xcode-derived-data/1", Action: schema.ActionDeleteTree, Path: "/Users/dev/Library/Developer/Xcode/DerivedData", Bytes: 3000000000, FP: fp(1001)},
		}},
		{Name: "glob, tool with params, and items out of order", NodeID: node, JobID: job, Items: []schema.CleanupItem{
			{ID: "installers/2", Action: schema.ActionDeleteGlob, Path: "/Users/dev/Downloads", Glob: "*.pkg", Bytes: 300000000, FP: fp(1002)},
			{ID: "docker-images/1", Action: schema.ActionDockerPruneImages, Path: "/Users/dev/Library/Containers/com.docker.docker/Data/vms/0/data", Bytes: 20000000000, Params: map[string]int64{schema.ParamUntilHours: 168}},
			{ID: "installers/1", Action: schema.ActionDeleteGlob, Path: "/Users/dev/Downloads", Glob: "*.dmg", Bytes: 600000000, FP: fp(1002)},
			{ID: "go-build-cache/1", Action: schema.ActionGoCacheTrim, Path: "/Users/dev/Library/Caches/go-build", Bytes: 2000000000, FP: fp(1003), Params: map[string]int64{schema.ParamUnusedDays: 7, "b_test": -1}},
		}},
		{Name: "path with separators, newline and UTF-8", NodeID: node, JobID: job, Items: []schema.CleanupItem{
			{ID: "node-modules/1", Action: schema.ActionDeleteTree, Path: "/home/dev/a,b:c\n“ünï”/node_modules", Bytes: 123456789, FP: schema.Fingerprint{Dev: 2049, Ino: 18446744073709551615, Kind: schema.FingerprintDir, Mtime: -1}},
			{ID: "temp/1", Action: schema.ActionDeleteContents, Path: `C:\Users\dev\AppData\Local\Temp`, Glob: "*", Bytes: 1500000000, FP: schema.Fingerprint{Kind: schema.FingerprintDir, Mtime: 1790000000}},
		}},
	}
}

func (v *vector) compute() {
	var e Encoder
	e.Plan(v.NodeID, v.JobID, v.Items)
	v.CanonicalHex = hex.EncodeToString(e.Bytes())
	v.Digest = PlanDigest(v.NodeID, v.JobID, v.Items)
}

func TestPlanDigestVectors(t *testing.T) {
	form := "SHA-256 over netstrings (<decimal UTF-8 byte length>:<bytes>,). Plan: tag towertail-cleanup-plan-v1, node_id, job_id (lowercase UUID text), item count, " +
		"then each item sorted by id (byte order): id, action, path, glob, bytes, fp.dev, fp.ino, fp.kind, fp.size, fp.mtime, param count, then name and value of each param sorted by name. " +
		"Numbers are decimal text, with - for a negative value. A missing glob or params is empty or 0."
	checkVectors(t, "../../testdata/cleanup-digest-v1.json", form, vectorInputs(), (*vector).compute)
}

func TestPlanDigestOrderFree(t *testing.T) {
	items := vectorInputs()[2].Items
	rev := make([]schema.CleanupItem, len(items))
	for i, it := range items {
		rev[len(items)-1-i] = it
	}
	if PlanDigest(node, job, items) != PlanDigest(node, job, rev) {
		t.Error("the digest changes with the item order")
	}
	if items[0].ID != "installers/2" {
		t.Error("PlanDigest changed the order of the items of the caller")
	}
}

func TestPlanDigestChangesOnField(t *testing.T) {
	base := schema.CleanupItem{ID: "a/1", Action: schema.ActionDeleteTree, Path: "/x", Bytes: 10, FP: fp(5)}
	want := PlanDigest(node, job, []schema.CleanupItem{base})
	changes := map[string]func(*schema.CleanupItem){
		"id":       func(it *schema.CleanupItem) { it.ID = "a/2" },
		"action":   func(it *schema.CleanupItem) { it.Action = schema.ActionDeleteContents },
		"path":     func(it *schema.CleanupItem) { it.Path = "/y" },
		"glob":     func(it *schema.CleanupItem) { it.Glob = "*" },
		"bytes":    func(it *schema.CleanupItem) { it.Bytes = 11 },
		"fp.dev":   func(it *schema.CleanupItem) { it.FP.Dev++ },
		"fp.ino":   func(it *schema.CleanupItem) { it.FP.Ino++ },
		"fp.kind":  func(it *schema.CleanupItem) { it.FP.Kind = schema.FingerprintFile },
		"fp.size":  func(it *schema.CleanupItem) { it.FP.Size = 1 },
		"fp.mtime": func(it *schema.CleanupItem) { it.FP.Mtime++ },
		"params":   func(it *schema.CleanupItem) { it.Params = map[string]int64{schema.ParamUnusedDays: 7} },
	}
	for name, change := range changes {
		it := base
		change(&it)
		if PlanDigest(node, job, []schema.CleanupItem{it}) == want {
			t.Errorf("a change of %s gives the same digest", name)
		}
	}
	if PlanDigest(job, node, []schema.CleanupItem{base}) == want {
		t.Error("swapped node and job ids give the same digest")
	}
	// The param count keeps the item bounds clear.
	a := []schema.CleanupItem{{ID: "a", Params: map[string]int64{"b": 1}}, {ID: "c"}}
	b := []schema.CleanupItem{{ID: "a"}, {ID: "c", Params: map[string]int64{"b": 1}}}
	if PlanDigest(node, job, a) == PlanDigest(node, job, b) {
		t.Error("params of two items give the same digest")
	}
}

func TestEncoderNetstring(t *testing.T) {
	var e Encoder
	e.String("a,b:c\nü")
	e.Int(-42)
	e.Uint(18446744073709551615)
	e.String("")
	want := "8:a,b:c\nü,3:-42,20:18446744073709551615,0:,"
	if got := string(e.Bytes()); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

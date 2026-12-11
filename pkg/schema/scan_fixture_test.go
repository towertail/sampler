package schema_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/towertail/sampler/internal/wiretest"
	"github.com/towertail/sampler/pkg/schema"
)

// TestScanFixtures decodes each line of testdata/scan-<name>.ndjson
// with no unknown keys. Together the fixtures must hold each key of the
// progress and result lines.
func TestScanFixtures(t *testing.T) {
	seen := map[string]map[string]bool{
		schema.ScanLineProgress: {},
		schema.ScanLineResult:   {},
	}
	for _, name := range []string{"darwin", "linux", "windows", "incremental", "incremental-fallback"} {
		raw, err := os.ReadFile("../../testdata/scan-" + name + ".ndjson")
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(bytes.NewReader(raw))
		sc.Buffer(nil, 16<<20)
		var last string
		for sc.Scan() {
			var l schema.ScanLine
			if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if l.V != schema.ScanVersion {
				t.Errorf("%s: v = %d", name, l.V)
			}
			var v any
			switch l.T {
			case schema.ScanLineProgress:
				v = &schema.ScanProgress{}
			case schema.ScanLineResult:
				v = &schema.ScanResult{}
			default:
				t.Fatalf("%s: unexpected line type %q", name, l.T)
			}
			dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
			dec.DisallowUnknownFields()
			if err := dec.Decode(v); err != nil {
				t.Fatalf("%s %s: %v", name, l.T, err)
			}
			var m any
			_ = json.Unmarshal(sc.Bytes(), &m)
			for k := range wiretest.Keys(m) {
				// Tree nodes at each depth count as the root node.
				if strings.HasPrefix(k, "tree.") {
					k = strings.ReplaceAll(k, "c[].", "")
				}
				seen[l.T][k] = true
			}
			if res, ok := v.(*schema.ScanResult); ok {
				checkScanMode(t, name, res)
				checkRecsRoundTrip(t, name, m, res)
			}
			last = l.T
		}
		if last != schema.ScanLineResult {
			t.Errorf("%s: last line is %q, want result", name, last)
		}
	}
	want := map[string]reflect.Type{
		schema.ScanLineProgress: reflect.TypeOf(schema.ScanProgress{}),
		schema.ScanLineResult:   reflect.TypeOf(schema.ScanResult{}),
	}
	for typ, rt := range want {
		for _, k := range sorted(schemaKeys(rt, "")) {
			if !seen[typ][k] {
				t.Errorf("%s key %q is in no scan fixture", typ, k)
			}
		}
	}
}

// checkScanMode checks the mode keys of a result: a fallback is a full
// walk, and an incremental scan has no fallback.
func checkScanMode(t *testing.T, name string, res *schema.ScanResult) {
	t.Helper()
	inc := res.Incremental
	switch {
	case res.Mode == "" && inc != nil:
		t.Errorf("%s: incremental with no mode", name)
	case res.Mode == schema.ScanModeIncremental && (inc == nil || inc.Fallback != "" || inc.BaseTS == ""):
		t.Errorf("%s: incremental scan with incremental = %+v", name, inc)
	case inc != nil && inc.Fallback != "" && res.Mode != schema.ScanModeFull:
		t.Errorf("%s: fallback %q with mode %q", name, inc.Fallback, res.Mode)
	case res.Mode != "" && res.Mode != schema.ScanModeFull && res.Mode != schema.ScanModeIncremental:
		t.Errorf("%s: mode %q", name, res.Mode)
	}
}

// checkRecsRoundTrip checks that the recs, with their items, encode to
// the same JSON as the fixture has.
func checkRecsRoundTrip(t *testing.T, name string, raw any, res *schema.ScanResult) {
	t.Helper()
	enc, err := json.Marshal(res.Recs)
	if err != nil {
		t.Fatal(err)
	}
	var got any
	_ = json.Unmarshal(enc, &got)
	want := raw.(map[string]any)["recs"]
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: recs do not round-trip", name)
	}
	for _, r := range res.Recs {
		for _, it := range r.Items {
			if _, ok := schema.KnownActions[it.Action]; !ok {
				t.Errorf("%s/%s: unknown action %q", name, it.ID, it.Action)
			}
		}
	}
}

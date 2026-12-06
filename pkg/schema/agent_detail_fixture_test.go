package schema_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/towertail/sampler/internal/wiretest"
	"github.com/towertail/sampler/pkg/schema"
)

const agentDetailFixturePath = "../../testdata/agent-detail-v1.json"

// agentDetailOmits lists keys that the fixture leaves out on purpose.
// An error result has no agent, and a good result has no error.
var agentDetailOmits = map[string]bool{
	"error":               true,
	"chain[].read_bytes":  true,
	"chain[].write_bytes": true,
	"chain[].read_bps":    true,
	"chain[].write_bps":   true,
	"chain[].gpu_pct":     true,
	"chain[].state":       true,
	"chain[].parent":      true,
	"chain[].agent_pid":   true,
	"tree[].read_bytes":   true,
	"tree[].write_bytes":  true,
	"tree[].read_bps":     true,
	"tree[].write_bps":    true,
	"tree[].gpu_pct":      true,
	"tree[].state":        true,
	"tree[].parent":       true,
}

func TestAgentDetailFixture(t *testing.T) {
	raw, err := os.ReadFile(agentDetailFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var d schema.AgentDetail
	if err := dec.Decode(&d); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if d.V != schema.AgentDetailVersion {
		t.Errorf("fixture v = %d, want %d", d.V, schema.AgentDetailVersion)
	}
	if d.Agent == nil || len(d.Chain) == 0 || len(d.Tree) == 0 {
		t.Fatalf("fixture misses agent, chain or tree: %+v", d)
	}

	var fixture any
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	want := wiretest.Keys(fixture)
	for _, k := range sorted(schemaKeys(reflect.TypeOf(d), "")) {
		if !want[k] && !agentDetailOmits[k] {
			t.Errorf("schema key %q is not in %s; update the fixture", k, agentDetailFixturePath)
		}
	}

	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var again any
	if err := json.Unmarshal(out, &again); err != nil {
		t.Fatal(err)
	}
	got := wiretest.Keys(again)
	for _, k := range sorted(want) {
		if !got[k] {
			t.Errorf("round trip lost key %q", k)
		}
	}
}

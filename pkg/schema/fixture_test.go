package schema_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/towertail/sampler/internal/wiretest"
	"github.com/towertail/sampler/pkg/schema"
)

const fixturePath = "../../testdata/sample-v1.json"

// fixtureOmits lists keys the fixture leaves out on purpose.
// procs.skipped is omitted when false, and true means items is empty.
// health.docker.error is set only when Docker cannot be read.
// An idle row has a short session: no version and no model.
var fixtureOmits = map[string]bool{
	"procs.skipped":                       true,
	"agents.idle.items[].session.version": true,
	"agents.idle.items[].session.model":   true,
	"health.docker.error":                 true,
	"health.crashes.error":                true,
}

func TestFixtureV1(t *testing.T) {
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var s schema.Sample
	if err := dec.Decode(&s); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if s.V != schema.SchemaVersion {
		t.Errorf("fixture v = %d, want %d", s.V, schema.SchemaVersion)
	}

	var fixture any
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	want := wiretest.Keys(fixture)

	out, err := json.Marshal(s)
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

	for _, k := range sorted(schemaKeys(reflect.TypeOf(s), "")) {
		if !want[k] && !fixtureOmits[k] {
			t.Errorf("schema key %q is not in %s; update the fixture", k, fixturePath)
		}
	}
}

// schemaKeys returns the key paths that the JSON tags of t declare. A
// type in itself, as a tree node, gives its keys one time.
func schemaKeys(t reflect.Type, prefix string, parents ...reflect.Type) map[string]bool {
	out := map[string]bool{}
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		if t.Kind() == reflect.Slice {
			prefix += "[]"
		}
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || slices.Contains(parents, t) {
		return out
	}
	parents = append(parents, t)
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		p := name
		if prefix != "" {
			p = prefix + "." + name
		}
		out[p] = true
		for k := range schemaKeys(f.Type, p, parents...) {
			out[k] = true
		}
	}
	return out
}

func sorted(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestFixtureHealthBlocks(t *testing.T) {
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture any
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	keys := wiretest.Keys(fixture)
	for _, k := range []string{
		"health.mounts.local", "health.mounts.network", "health.mounts.virtual", "health.mounts.network_by_type",
		"health.docker.collected_ts", "health.docker.volumes", "health.docker.volumes_unused",
		"health.docker.images", "health.docker.images_unused",
		"health.docker.containers", "health.docker.containers_stopped", "health.docker.build_cache",
		"health.docker.reclaimable.volumes", "health.docker.reclaimable.images",
		"health.docker.reclaimable.containers", "health.docker.reclaimable.build_cache", "health.docker.reclaimable.total",
		"health.docker.runtime.name", "health.docker.runtime.state",
		"health.docker.runtime.socket", "health.docker.runtime.answers",
		"health.nfs.window_s", "health.nfs.log", "health.nfs.sources[].source",
		"health.nfs.sources[].mounts_per_h", "health.nfs.sources[].resets_per_h",
		"health.nfs.sources[].not_responding_per_h",
		"health.crashes.panics_7d", "health.crashes.panics[].ts", "health.crashes.panics[].message",
		"health.crashes.panics[].kext", "health.crashes.panics[].uptime_s",
		"health.crashes.panics[].os_version", "health.crashes.panics[].incident",
		"health.crashes.panics[].file",
		"health.sampler.sample_ms", "health.sampler.timeouts_10m", "health.sampler.timeout_collectors",
		"health.sampler.collectors[].name", "health.sampler.collectors[].tier",
		"health.sampler.collectors[].took_ms", "health.sampler.collectors[].result",
		"health.sampler.collectors[].last_ts",
	} {
		if !keys[k] {
			t.Errorf("fixture lacks key %q", k)
		}
	}
}

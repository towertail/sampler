package attrib

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func cachedEngine(t *testing.T, clk *fakeClock) *Attributor {
	t.Helper()
	fa := &fakeAgent{
		keys:     []string{"TT_ENV"},
		argNames: []string{"claude"},
		detail:   titleDetail,
	}
	eng := NewAttributor([]AgentProfile{fa}, []DriverProfile{fakeDriver{"term", 5}}, Options{
		UID:  testUID,
		Now:  clk.Now,
		Env:  fakeEnv(func(int32, []string) Env { return Env{"TT_ENV": "ENV-SECRET-VALUE"} }),
		Args: func(int32) []string { return []string{"claude", "--ARGV-SECRET"} },
	})
	tbl := table(ent(1, 0, "launchd"), ent(10, 1, "term"), ent(100, 10, "claude"))
	eng.Sample(context.Background(), tbl, nil, false)
	return eng
}

func TestCacheRoundTrip(t *testing.T) {
	clk := newClock()
	eng := cachedEngine(t, clk)
	var buf bytes.Buffer
	if err := eng.SaveCache(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(buf.String(), `{"v":1,"entries":[`) {
		t.Errorf("file = %s", buf.String())
	}

	next := NewAttributor(nil, nil, Options{Now: clk.Now})
	if err := next.LoadCache(bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatal(err)
	}
	if len(next.cache) != 1 {
		t.Fatalf("cache has %d entries, want 1", len(next.cache))
	}
	got, want := next.cache[procKey{100, 100*1000 + 1}], eng.cache[procKey{100, 100*1000 + 1}]
	if got == nil || got.agent != want.agent || !got.at.Equal(want.at) {
		t.Errorf("entry = %+v, want %+v", got, want)
	}
	if len(got.layers) != 1 || got.layers[0].Ctx["name"] != "term" {
		t.Errorf("layers = %+v", got.layers)
	}

	// Entries older than 24 h drop.
	clk.Add(25 * time.Hour)
	old := NewAttributor(nil, nil, Options{Now: clk.Now})
	if err := old.LoadCache(bytes.NewReader(buf.Bytes())); err != nil || len(old.cache) != 0 {
		t.Errorf("old load: %v, %d entries", err, len(old.cache))
	}
}

func TestCacheBadFile(t *testing.T) {
	clk := newClock()
	eng := cachedEngine(t, clk)
	if len(eng.cache) == 0 {
		t.Fatal("cache is empty")
	}
	if err := eng.LoadCache(strings.NewReader(`{"v":2,"entries":[]}`)); err == nil {
		t.Error("version 2 gave no error")
	}
	if len(eng.cache) != 0 {
		t.Errorf("cache has %d entries after a bad file", len(eng.cache))
	}
	eng = cachedEngine(t, clk)
	if err := eng.LoadCache(strings.NewReader(`not json`)); err == nil || len(eng.cache) != 0 {
		t.Errorf("bad json: %v, %d entries", err, len(eng.cache))
	}
}

func TestCacheHasNoEnvOrArgs(t *testing.T) {
	eng := cachedEngine(t, newClock())
	var buf bytes.Buffer
	if err := eng.SaveCache(&buf); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"ENV-SECRET-VALUE", "ARGV-SECRET"} {
		if strings.Contains(buf.String(), secret) {
			t.Errorf("cache holds %q: %s", secret, buf.String())
		}
	}
	if !strings.Contains(buf.String(), "detailed") {
		t.Errorf("cache has no detail: %s", buf.String())
	}
}

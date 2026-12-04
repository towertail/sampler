package tier

import (
	"reflect"
	"testing"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

func TestLogTimeoutsWindow(t *testing.T) {
	now := time.Now()
	l := NewLog()
	l.Record("ports", 2, time.Second, schema.RunTimeout, now.Add(-11*time.Minute))
	l.Record("procs", 2, time.Second, schema.RunTimeout, now.Add(-5*time.Minute))
	l.Record("docker", 2, time.Second, schema.RunTimeout, now.Add(-time.Minute))
	l.Record("docker", 2, time.Second, schema.RunTimeout, now.Add(-30*time.Second))
	info := l.Info(now, 1500*time.Millisecond)
	if info.Timeouts10m != 3 {
		t.Errorf("timeouts = %d, want 3", info.Timeouts10m)
	}
	if want := []string{"docker", "procs"}; !reflect.DeepEqual(info.TimeoutCollectors, want) {
		t.Errorf("names = %v, want %v", info.TimeoutCollectors, want)
	}
	if info.SampleMs != 1500 {
		t.Errorf("sample_ms = %d", info.SampleMs)
	}
}

func TestLogTimeoutsDropped(t *testing.T) {
	now := time.Now()
	l := NewLog()
	l.Record("ports", 2, 0, schema.RunTimeout, now.Add(-11*time.Minute))
	if info := l.Info(now, 0); info.Timeouts10m != 0 || info.TimeoutCollectors != nil {
		t.Errorf("info = %+v, want no timeouts", info)
	}
}

func TestLogCollectorsKeepLastTS(t *testing.T) {
	now := time.Now()
	l := NewLog()
	l.Record("ports", 2, 2*time.Second, schema.RunOK, now.Add(-time.Minute))
	l.Record("cpu", 1, time.Second, schema.RunOK, now)
	l.Record("ports", 2, 3*time.Second, schema.RunBusy, now)
	l.Record("mem", 1, 0, schema.RunOff, now)
	info := l.Info(now, 0)
	var names []string
	for _, c := range info.Collectors {
		names = append(names, c.Name)
	}
	if want := []string{"cpu", "mem", "ports"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("order = %v, want %v", names, want)
	}
	ports := info.Collectors[2]
	if ports.Result != schema.RunBusy || ports.TookMs != 3000 || ports.LastTS != schema.FormatTS(now.Add(-time.Minute)) {
		t.Errorf("ports = %+v", ports)
	}
	if info.Collectors[1].LastTS != "" {
		t.Errorf("off collector has last_ts %q", info.Collectors[1].LastTS)
	}
	if info.Timeouts10m != 0 {
		t.Errorf("busy counted as a timeout")
	}
}

func TestRecordResult(t *testing.T) {
	now := time.Now()
	l := NewLog()
	RecordResult(l, "a", 2, Result[int]{Has: true, At: now, Took: time.Second}, now)
	RecordResult(l, "b", 2, Result[int]{Has: true, At: now, Errs: []string{"x"}}, now)
	RecordResult(l, "c", 2, Result[int]{Waited: 3 * time.Second, Skip: &schema.SkippedCollector{Reason: schema.SkipTimeout}}, now)
	got := map[string]schema.CollectorRun{}
	for _, c := range l.Info(now, 0).Collectors {
		got[c.Name] = c
	}
	if got["a"].Result != "ok" || got["a"].TookMs != 1000 {
		t.Errorf("a = %+v", got["a"])
	}
	if got["b"].Result != "error" {
		t.Errorf("b = %+v", got["b"])
	}
	if got["c"].Result != "timeout" || got["c"].TookMs != 3000 {
		t.Errorf("c = %+v", got["c"])
	}
}

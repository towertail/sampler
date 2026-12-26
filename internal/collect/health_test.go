package collect

import (
	"testing"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

func TestApplyProcs(t *testing.T) {
	var capped []proctree.Entry
	for i := int32(1); i <= 5; i++ {
		capped = append(capped, proctree.Entry{PID: i, Name: "p"})
		capped = append(capped, proctree.Entry{PID: 100 + i, PPID: i, Zombie: true})
	}
	tests := []struct {
		name    string
		entries []proctree.Entry
		check   func(t *testing.T, h schema.HealthInfo)
	}{
		{"zombies by parent", []proctree.Entry{
			{PID: 1, PPID: 0, Name: "init"},
			{PID: 10, PPID: 1, Name: "firebolt"},
			{PID: 20, PPID: 1, Name: "cron"},
			{PID: 11, PPID: 10, Name: "oom_tripwire", Zombie: true},
			{PID: 12, PPID: 10, Name: "oom_tripwire", Zombie: true},
			{PID: 13, PPID: 10, Name: "oom_tripwire", Zombie: true},
			{PID: 21, PPID: 20, Name: "sh", Zombie: true},
		}, func(t *testing.T, h schema.HealthInfo) {
			if h.Procs != 7 {
				t.Errorf("Procs = %d, want 7", h.Procs)
			}
			if h.Zombies == nil || *h.Zombies != 4 {
				t.Fatalf("Zombies = %v, want 4", h.Zombies)
			}
			if len(h.ZombieParents) != 2 {
				t.Fatalf("ZombieParents = %+v", h.ZombieParents)
			}
			if p := h.ZombieParents[0]; p.PID != 10 || p.Name != "firebolt" || p.Count != 3 {
				t.Errorf("top parent = %+v", p)
			}
		}},
		{"no zombies", []proctree.Entry{{PID: 1, Name: "init"}}, func(t *testing.T, h schema.HealthInfo) {
			if h.Zombies == nil || *h.Zombies != 0 {
				t.Errorf("Zombies = %v, want 0", h.Zombies)
			}
			if h.ZombieParents != nil {
				t.Errorf("ZombieParents should be nil, got %+v", h.ZombieParents)
			}
		}},
		{"caps parents", capped, func(t *testing.T, h schema.HealthInfo) {
			if len(h.ZombieParents) != maxZombieParents {
				t.Errorf("got %d parents, want %d", len(h.ZombieParents), maxZombieParents)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var h schema.HealthInfo
			applyProcs(&h, proctree.NewTable(tt.entries))
			tt.check(t, h)
		})
	}
}

func TestHealthLive(t *testing.T) {
	h, errs := Health()
	if len(errs) > 0 {
		t.Fatalf("errs: %v", errs)
	}
	if h.Procs < 1 {
		t.Errorf("Procs = %d", h.Procs)
	}
}

package collect

import (
	"sort"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

// maxZombieParents caps how many zombie parents a sample carries.
const maxZombieParents = 3

// Health collects cheap host-level health signals. It does one pass over
// the process table and reads a few kernel counters. Each platform file
// fills what the OS exposes.
func Health() (schema.HealthInfo, []string) {
	var h schema.HealthInfo
	errs := healthPlatform(&h)
	return h, errs
}

// applyProcs sets the process count, zombie count, and the top zombie
// parents from the process table.
func applyProcs(h *schema.HealthInfo, tbl proctree.Table) {
	h.Procs = tbl.Len()
	byParent := map[int32]int{}
	zombies := 0
	for _, e := range tbl.All() {
		if e.Zombie {
			zombies++
			byParent[e.PPID]++
		}
	}
	h.Zombies = &zombies
	if zombies == 0 {
		return
	}
	parents := make([]schema.ZombieParent, 0, len(byParent))
	for pid, n := range byParent {
		p, _ := tbl.Get(pid)
		parents = append(parents, schema.ZombieParent{PID: pid, Name: p.Name, Count: n})
	}
	sort.Slice(parents, func(i, j int) bool {
		if parents[i].Count != parents[j].Count {
			return parents[i].Count > parents[j].Count
		}
		return parents[i].PID < parents[j].PID
	})
	if len(parents) > maxZombieParents {
		parents = parents[:maxZombieParents]
	}
	h.ZombieParents = parents
}

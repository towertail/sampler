package collect

import (
	"golang.org/x/sys/unix"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

// memPressurePct returns the share of memory in use, 0…100, from the
// free memory percentage of the kernel.
func memPressurePct(freePct uint32) int {
	if freePct >= 100 {
		return 0
	}
	return 100 - int(freePct)
}

func healthPlatform(h *schema.HealthInfo) []string {
	var errs []string

	if tbl, err := proctree.Read(); err != nil {
		errs = append(errs, "health.procs: "+err.Error())
	} else {
		applyProcs(h, tbl)
		used := int64(h.Procs)
		h.PidsUsed = &used
	}
	if v, err := unix.SysctlUint32("kern.maxproc"); err == nil {
		m := int64(v)
		h.PidsMax = &m
	}

	used, e1 := unix.SysctlUint32("kern.num_files")
	max, e2 := unix.SysctlUint32("kern.maxfiles")
	if e1 == nil && e2 == nil {
		u, m := int64(used), int64(max)
		h.FilesUsed = &u
		h.FilesMax = &m
	}

	// 1 = normal, 2 = warn, 4 = critical.
	if v, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level"); err == nil {
		lvl := int(v)
		h.MemPressure = &lvl
	}
	// kern.memorystatus_level is the free memory percentage. The "memory_pressure" tool shows the same value.
	if v, err := unix.SysctlUint32("kern.memorystatus_level"); err == nil {
		p := memPressurePct(v)
		h.MemPressurePct = &p
	}
	return errs
}

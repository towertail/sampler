package collect

import (
	"strings"

	"github.com/shirou/gopsutil/v4/disk"
	"github.com/towertail/sampler/pkg/schema"
)

// Mounts counts the mounts by class. It reads the mount table only and
// does not call statfs.
func Mounts() (schema.MountInfo, []string) {
	parts, err := partitions()
	if err != nil {
		return countMounts(parts), []string{"mounts: " + err.Error()}
	}
	return countMounts(parts), nil
}

func countMounts(parts []disk.PartitionStat) schema.MountInfo {
	var m schema.MountInfo
	for _, p := range parts {
		switch classify(p) {
		case mountNetwork:
			m.Network++
			if m.NetworkByType == nil {
				m.NetworkByType = map[string]int{}
			}
			m.NetworkByType[strings.ToLower(p.Fstype)]++
		case mountVirtual:
			m.Virtual++
		default:
			m.Local++
		}
	}
	return m
}

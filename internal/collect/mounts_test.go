package collect

import (
	"reflect"
	"testing"

	"github.com/shirou/gopsutil/v4/disk"
)

func TestCountMounts(t *testing.T) {
	var parts []disk.PartitionStat
	add := func(fs string, n int) {
		for range n {
			parts = append(parts, disk.PartitionStat{Fstype: fs, Mountpoint: "/m"})
		}
	}
	add("nfs", 3)
	add("smbfs", 1)
	add("apfs", 2)
	add("devfs", 1)
	got := countMounts(parts)
	if got.Local != 2 || got.Network != 4 || got.Virtual != 1 {
		t.Errorf("counts = %+v, want local 2, network 4, virtual 1", got)
	}
	if want := map[string]int{"nfs": 3, "smbfs": 1}; !reflect.DeepEqual(got.NetworkByType, want) {
		t.Errorf("by type = %v, want %v", got.NetworkByType, want)
	}
}

func TestCountMountsNoNetwork(t *testing.T) {
	got := countMounts([]disk.PartitionStat{{Fstype: "ext4"}})
	if got.NetworkByType != nil {
		t.Errorf("by type = %v, want nil", got.NetworkByType)
	}
}

//go:build !linux && !darwin && !windows

package scan

import "syscall"

// ctimeNs is 0 here: an incremental scan then compares only the mtime
// and the inode.
func ctimeNs(*syscall.Stat_t) int64 { return 0 }

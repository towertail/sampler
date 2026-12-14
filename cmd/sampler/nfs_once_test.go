//go:build !windows

package main

import (
	"testing"

	"github.com/towertail/sampler/pkg/schema"
)

func TestRunOnceNoNFSLog(t *testing.T) {
	_, reads := nfsTestHome(t)
	s := runOnceSample(t, "--once", "--no-ports", "--no-proc", "--no-nfs-log")
	if got := reads.Load(); got != 0 {
		t.Errorf("log reads = %d with --no-nfs-log", got)
	}
	got := nfsCollectors(s)
	if got["nfs_log"].Result != schema.RunOff {
		t.Errorf("nfs_log = %+v, want off", got["nfs_log"])
	}
	if s.Health.NFS != nil && s.Health.NFS.Log {
		t.Errorf("nfs.log is true with --no-nfs-log")
	}
}

func TestRunOnceReadsLogEachMinute(t *testing.T) {
	_, reads := nfsTestHome(t)
	s := runOnceSample(t, "--once", "--no-ports", "--no-proc")
	if got := reads.Load(); got != 1 {
		t.Fatalf("log reads = %d, want 1", got)
	}
	if s.Health.NFS == nil || !s.Health.NFS.Log {
		t.Errorf("nfs = %+v, want log true", s.Health.NFS)
	}
	// The state of the first run holds the time of the read.
	runOnceSample(t, "--once", "--no-ports", "--no-proc")
	if got := reads.Load(); got != 1 {
		t.Errorf("log reads = %d after the second run, want 1", got)
	}
}

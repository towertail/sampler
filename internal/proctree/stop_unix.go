//go:build !windows

package proctree

import (
	"errors"
	"syscall"
)

// signalPID sends SIGKILL or SIGTERM to pid. tree is not used: the caller
// lists each process of the tree.
func signalPID(pid int32, kill, _ bool) error {
	sig := syscall.SIGTERM
	if kill {
		sig = syscall.SIGKILL
	}
	err := syscall.Kill(int(pid), sig)
	if errors.Is(err, syscall.ESRCH) {
		return ErrGone
	}
	return err
}

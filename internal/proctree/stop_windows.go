//go:build windows

package proctree

import (
	"errors"
	"os/exec"
)

// exitNotFound is the taskkill exit code for a missing process.
const exitNotFound = 128

// signalPID runs taskkill.exe with no shell. kill adds /F and tree adds /T.
func signalPID(pid int32, kill, tree bool) error {
	err := exec.Command("taskkill.exe", taskkillArgs(pid, kill, tree)...).Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == exitNotFound {
		return ErrGone
	}
	return err
}

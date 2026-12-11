//go:build !darwin && !linux

package cleanup

import (
	"errors"
	"os"
)

// fdPath is not available. Cleanup runs only on macOS and Linux.
func fdPath(*os.Root) (string, error) { return "", errors.New("no real path on this OS") }

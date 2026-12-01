//go:build !linux && !darwin && !windows

package attrib

import "errors"

func rawEnv(pid int32) ([]byte, error) { return nil, errors.ErrUnsupported }

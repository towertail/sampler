package attrib

import (
	"bytes"
	"encoding/binary"
	"errors"

	"golang.org/x/sys/unix"
)

func rawEnv(pid int32) ([]byte, error) {
	b, err := unix.SysctlRaw("kern.procargs2", int(pid))
	if err != nil {
		return nil, err
	}
	env := procArgsEnv(b)
	if env == nil {
		return nil, errors.New("short procargs2")
	}
	return env, nil
}

// procArgsEnv returns the env part of a kern.procargs2 blob: argc, the
// exec path, NUL padding, argc argv strings, then the env strings.
func procArgsEnv(b []byte) []byte {
	if len(b) < 4 {
		return nil
	}
	argc := int(binary.NativeEndian.Uint32(b))
	b = b[4:]
	i := bytes.IndexByte(b, 0)
	if i < 0 {
		return nil
	}
	b = bytes.TrimLeft(b[i:], "\x00")
	for ; argc > 0; argc-- {
		i := bytes.IndexByte(b, 0)
		if i < 0 {
			return nil
		}
		b = b[i+1:]
	}
	return b
}

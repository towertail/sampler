package attrib

import (
	"strings"

	"github.com/shirou/gopsutil/v4/process"
)

func rawEnv(pid int32) ([]byte, error) {
	p, err := process.NewProcess(pid)
	if err != nil {
		return nil, err
	}
	env, err := p.Environ()
	if err != nil {
		return nil, err
	}
	return []byte(strings.Join(env, "\x00")), nil
}

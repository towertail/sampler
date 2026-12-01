package attrib

import (
	"os"
	"strconv"
)

func rawEnv(pid int32) ([]byte, error) {
	return os.ReadFile("/proc/" + strconv.Itoa(int(pid)) + "/environ")
}

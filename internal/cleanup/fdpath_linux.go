package cleanup

import (
	"os"
	"strconv"
)

// fdPath returns the path that the kernel has for the open folder r
// (/proc/self/fd).
func fdPath(r *os.Root) (string, error) {
	f, err := r.Open(".")
	if err != nil {
		return "", err
	}
	defer f.Close()
	return os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd())))
}

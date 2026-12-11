package cleanup

import (
	"bytes"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// fdPath returns the path that the kernel has for the open folder r
// (fcntl F_GETPATH).
func fdPath(r *os.Root) (string, error) {
	f, err := r.Open(".")
	if err != nil {
		return "", err
	}
	defer f.Close()
	// MAXPATHLEN bytes, aligned for the Fstore_t cast.
	var buf [unix.PathMax / 8]uint64
	if err := unix.FcntlFstore(f.Fd(), unix.F_GETPATH, (*unix.Fstore_t)(unsafe.Pointer(&buf[0]))); err != nil {
		return "", err
	}
	b := unsafe.Slice((*byte)(unsafe.Pointer(&buf[0])), len(buf)*8)
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b), nil
}

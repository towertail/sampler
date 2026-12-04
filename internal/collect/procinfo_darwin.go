//go:build darwin

package collect

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// Calls and flavors of proc_info(2) from <sys/proc_info.h>.
const (
	procInfoCallPIDInfo   = 2
	procInfoCallPIDFDInfo = 3

	procPIDListFDs           = 1
	procPIDFDSocketInfo      = 3
	proxFDTypeSocket         = 2
	sockInfoKindIn           = 1
	sockInfoKindTCP          = 2
	inIPv4Flag          byte = 1
)

// procFDInfo mirrors struct proc_fdinfo.
type procFDInfo struct {
	FD   int32
	Type uint32
}

// procFileInfo mirrors struct proc_fileinfo.
type procFileInfo struct {
	OpenFlags  uint32
	Status     uint32
	Offset     int64
	Type       int32
	GuardFlags uint32
}

// vinfoStat mirrors struct vinfo_stat.
type vinfoStat struct {
	Dev       uint32
	Mode      uint16
	Nlink     uint16
	Ino       uint64
	UID       uint32
	GID       uint32
	Atime     int64
	AtimeNsec int64
	Mtime     int64
	MtimeNsec int64
	Ctime     int64
	CtimeNsec int64
	BirthTime int64
	BirthNsec int64
	Size      int64
	Blocks    int64
	Blksize   int32
	Flags     uint32
	Gen       uint32
	Rdev      uint32
	Qspare    [2]int64
}

// sockBufInfo mirrors struct sockbuf_info.
type sockBufInfo struct {
	CC, HiWat, MbCnt, MbMax, LowAt uint32
	Flags, Timeo                   int16
}

// inSockInfo mirrors struct in_sockinfo. The addresses are unions of
// in4in6_addr and in6_addr: an IPv4 address is in the last 4 bytes.
// The ports hold network byte order.
type inSockInfo struct {
	FPort  int32
	LPort  int32
	GenCnt uint64
	Flags  uint32
	Flow   uint32
	VFlag  uint8
	IPTTL  uint8
	_      [2]byte
	Rfu1   uint32
	FAddr  [16]byte
	LAddr  [16]byte
	V4Tos  uint8
	V6Hlim uint8
	_      [2]byte
	V6Cksm int32
	V6Idx  uint16
	V6Hops int16
}

// tcpSockInfo mirrors struct tcp_sockinfo.
type tcpSockInfo struct {
	Ini   inSockInfo
	State int32
	Timer [4]int32
	Mss   int32
	Flags uint32
	Rfu1  uint32
	Tp    uint64
}

// socketInfo mirrors struct socket_info. Proto holds the soi_proto union.
type socketInfo struct {
	Stat     vinfoStat
	So, Pcb  uint64
	Type     int32
	Protocol int32
	Family   int32
	Options  int16
	Linger   int16
	State    int16
	Qlen     int16
	IncQlen  int16
	QLimit   int16
	Timeo    int16
	Error    uint16
	OobMark  uint32
	Rcv, Snd sockBufInfo
	Kind     int32
	Rfu1     uint32
	Proto    [528]byte
}

// socketFDInfo mirrors struct socket_fdinfo.
type socketFDInfo struct {
	Pfi procFileInfo
	Psi socketInfo
}

// in returns the in_sockinfo part of the socket, for UDP and TCP kinds.
func (s *socketFDInfo) in() *inSockInfo {
	return (*inSockInfo)(unsafe.Pointer(&s.Psi.Proto[0]))
}

// tcp returns the tcp_sockinfo part of the socket.
func (s *socketFDInfo) tcp() *tcpSockInfo {
	return (*tcpSockInfo)(unsafe.Pointer(&s.Psi.Proto[0]))
}

// libprocCall calls proc_info(2) without cgo. It returns the byte count. A
// nil buf asks for the size of the data.
func libprocCall(call int32, pid int32, flavor uint32, arg uint64, buf []byte) (int, error) {
	var p unsafe.Pointer
	if len(buf) > 0 {
		p = unsafe.Pointer(&buf[0])
	}
	r, _, errno := unix.Syscall6(unix.SYS_PROC_INFO,
		uintptr(call), uintptr(pid), uintptr(flavor), uintptr(arg), uintptr(p), uintptr(len(buf)))
	if errno != 0 {
		return 0, errno
	}
	return int(int32(r)), nil
}

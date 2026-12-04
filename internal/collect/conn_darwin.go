//go:build darwin

package collect

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/shirou/gopsutil/v4/net"
	"golang.org/x/sys/unix"
)

// connections lists the TCP and UDP sockets. It reads them with libproc.
// When that fails as a whole, it runs lsof. gopsutil runs lsof with no
// timeout and lsof stats each mount, so one stuck NFS mount blocks it.
func connections(ctx context.Context, maxConn int) ([]net.ConnectionStat, error) {
	conns, err := libprocConnections(ctx, maxConn)
	if err == nil || ctx.Err() != nil {
		return conns, err
	}
	conns, lerr := lsofConnections(ctx)
	if lerr != nil {
		return nil, fmt.Errorf("libproc: %v; lsof: %w", err, lerr)
	}
	if len(conns) > maxConn {
		conns = conns[:maxConn]
	}
	return conns, nil
}

// libprocConnections reads the sockets of all processes with proc_info.
// It skips a process that it cannot read (EPERM, ESRCH).
func libprocConnections(ctx context.Context, maxConn int) ([]net.ConnectionStat, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	var (
		out []net.ConnectionStat
		ok  bool
	)
	for i := range procs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid := procs[i].Proc.P_pid
		if pid <= 0 {
			continue
		}
		fds, err := listFDs(pid)
		if err != nil {
			if !ok && !errors.Is(err, unix.EPERM) && !errors.Is(err, unix.ESRCH) {
				return nil, err
			}
			continue
		}
		ok = true
		for _, fd := range fds {
			if fd.Type != proxFDTypeSocket {
				continue
			}
			var si socketFDInfo
			buf := unsafe.Slice((*byte)(unsafe.Pointer(&si)), unsafe.Sizeof(si))
			n, err := libprocCall(procInfoCallPIDFDInfo, pid, procPIDFDSocketInfo, uint64(fd.FD), buf)
			if err != nil || n < int(unsafe.Sizeof(si)) {
				continue
			}
			if c, ok := socketStat(pid, uint32(fd.FD), &si); ok {
				out = append(out, c)
				if len(out) >= maxConn {
					return out, nil
				}
			}
		}
	}
	return out, nil
}

// listFDs returns the open descriptors of one process.
func listFDs(pid int32) ([]procFDInfo, error) {
	size, err := libprocCall(procInfoCallPIDInfo, pid, procPIDListFDs, 0, nil)
	if err != nil {
		return nil, err
	}
	// Room for descriptors that open between the two calls.
	fds := make([]procFDInfo, size/int(unsafe.Sizeof(procFDInfo{}))+16)
	buf := unsafe.Slice((*byte)(unsafe.Pointer(&fds[0])), len(fds)*int(unsafe.Sizeof(fds[0])))
	n, err := libprocCall(procInfoCallPIDInfo, pid, procPIDListFDs, 0, buf)
	if err != nil {
		return nil, err
	}
	return fds[:n/int(unsafe.Sizeof(fds[0]))], nil
}

// Darwin address families and TCP states from <sys/socket.h> and <sys/proc_info.h>.
const (
	afInet  = 2
	afInet6 = 30
)

var tcpStates = [...]string{"CLOSED", "LISTEN", "SYN_SENT", "SYN_RECEIVED", "ESTABLISHED",
	"CLOSE_WAIT", "FIN_WAIT_1", "CLOSING", "LAST_ACK", "FIN_WAIT_2", "TIME_WAIT"}

// socketStat maps one socket to a ConnectionStat. It skips other kinds.
func socketStat(pid int32, fd uint32, si *socketFDInfo) (net.ConnectionStat, bool) {
	s := &si.Psi
	if s.Family != afInet && s.Family != afInet6 {
		return net.ConnectionStat{}, false
	}
	c := net.ConnectionStat{Fd: fd, Family: uint32(s.Family), Type: uint32(s.Type), Pid: pid}
	var in *inSockInfo
	switch {
	case s.Protocol == unix.IPPROTO_TCP && s.Kind == sockInfoKindTCP:
		t := si.tcp()
		in = &t.Ini
		c.Status = "NONE"
		if t.State >= 0 && int(t.State) < len(tcpStates) {
			c.Status = tcpStates[t.State]
		}
	case s.Protocol == unix.IPPROTO_UDP && s.Kind == sockInfoKindIn:
		in = si.in()
		c.Status = "NONE"
	default:
		return net.ConnectionStat{}, false
	}
	c.Laddr = net.Addr{IP: inAddr(in, &in.LAddr), Port: inPort(in.LPort)}
	c.Raddr = net.Addr{Port: inPort(in.FPort)}
	if c.Raddr.Port != 0 {
		c.Raddr.IP = inAddr(in, &in.FAddr)
	}
	return c, true
}

// inPort converts a port that the kernel keeps in network byte order.
// All macOS targets are little endian.
func inPort(p int32) uint32 { return uint32(bits.ReverseBytes16(uint16(p))) }

func inAddr(in *inSockInfo, a *[16]byte) string {
	if in.VFlag&inIPv4Flag != 0 {
		return netip.AddrFrom4([4]byte(a[12:16])).String()
	}
	return netip.AddrFrom16(*a).String()
}

// lsofConnections runs lsof as the fallback. -b and -w stop the calls
// that block, -S 2 limits the wait for a stat, and ctx kills lsof.
func lsofConnections(ctx context.Context) ([]net.ConnectionStat, error) {
	cmd := exec.CommandContext(ctx, "lsof", "-b", "-w", "-n", "-P", "-S", "2", "-i", "-F", "pPtTn")
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	conns, perr := parseLsofF(out)
	werr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if perr != nil {
		return nil, perr
	}
	// lsof exits 1 when it has a warning or no match.
	var ee *exec.ExitError
	if werr != nil && !(errors.As(werr, &ee) && ee.ExitCode() == 1) {
		return nil, werr
	}
	return conns, nil
}

// parseLsofF reads the -F output of lsof for network files. Each file
// starts with an f line. The t, P, n and TST lines follow.
func parseLsofF(r io.Reader) ([]net.ConnectionStat, error) {
	var (
		out  []net.ConnectionStat
		pid  int32
		cur  *net.ConnectionStat
		have bool
	)
	flush := func() {
		if cur != nil && have {
			out = append(out, *cur)
		}
		cur, have = nil, false
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		val := line[1:]
		switch line[0] {
		case 'p':
			flush()
			n, err := strconv.ParseInt(val, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("lsof pid %q: %w", val, err)
			}
			pid = int32(n)
		case 'f':
			flush()
			cur = &net.ConnectionStat{Pid: pid, Status: "NONE"}
		case 't':
			if cur != nil {
				cur.Family = afInet
				if val == "IPv6" {
					cur.Family = afInet6
				}
			}
		case 'P':
			if cur != nil {
				switch val {
				case "TCP":
					cur.Type = sockStream
				case "UDP":
					cur.Type = sockDgram
				}
			}
		case 'n':
			if cur != nil && cur.Type != 0 {
				cur.Laddr, cur.Raddr, have = parseLsofName(val)
			}
		case 'T':
			if st, ok := strings.CutPrefix(val, "ST="); ok && cur != nil {
				cur.Status = st
			}
		}
	}
	flush()
	return out, sc.Err()
}

// parseLsofName splits "laddr->raddr" or "laddr". A wildcard host gives
// an empty IP for the remote side and the any address for the local side.
func parseLsofName(name string) (l, r net.Addr, ok bool) {
	local, remote, _ := strings.Cut(name, "->")
	l, ok = parseHostPort(local)
	if !ok {
		return l, r, false
	}
	if remote != "" {
		r, _ = parseHostPort(remote)
	}
	return l, r, true
}

func parseHostPort(s string) (net.Addr, bool) {
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return net.Addr{}, false
	}
	host, port := strings.Trim(s[:i], "[]"), s[i+1:]
	a := net.Addr{IP: host}
	if host == "*" {
		a.IP = "0.0.0.0"
	}
	if port != "*" {
		n, err := strconv.ParseUint(port, 10, 32)
		if err != nil {
			return net.Addr{}, false
		}
		a.Port = uint32(n)
	}
	return a, true
}

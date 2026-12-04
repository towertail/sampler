//go:build darwin

package collect

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"

	gnet "github.com/shirou/gopsutil/v4/net"
)

const lsofFixture = `p186
f19
tIPv4
PTCP
n127.0.0.1:62713->127.0.0.1:9000
TST=ESTABLISHED
TQR=0
TQS=0
f23
tIPv4
PTCP
n127.0.0.1:62720
TST=LISTEN
TQR=0
TQS=0
p650
f18
tIPv4
PUDP
n*:*
f20
tIPv6
PUDP
n*:5353
p681
f9
tIPv6
PTCP
n[::1]:49152
TST=LISTEN
f10
tIPv4
PTCP
n*:7000
TST=LISTEN
`

func TestParseLsofF(t *testing.T) {
	got, err := parseLsofF(strings.NewReader(lsofFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 {
		t.Fatalf("got %d rows: %+v", len(got), got)
	}
	est := got[0]
	if est.Pid != 186 || est.Type != sockStream || est.Status != "ESTABLISHED" ||
		est.Laddr.IP != "127.0.0.1" || est.Laddr.Port != 62713 || est.Raddr.Port != 9000 {
		t.Errorf("established row = %+v", est)
	}
	if l := got[1]; l.Status != "LISTEN" || l.Laddr.Port != 62720 || l.Raddr.Port != 0 {
		t.Errorf("listen row = %+v", l)
	}
	if u := got[2]; u.Pid != 650 || u.Type != sockDgram || u.Laddr.Port != 0 {
		t.Errorf("udp row = %+v", u)
	}
	if u := got[3]; u.Family != afInet6 || u.Laddr.Port != 5353 {
		t.Errorf("udp6 row = %+v", u)
	}
	if l := got[4]; l.Pid != 681 || l.Laddr.IP != "::1" || l.Laddr.Port != 49152 || l.Family != afInet6 {
		t.Errorf("tcp6 row = %+v", l)
	}
	if l := got[5]; l.Laddr.IP != "0.0.0.0" || l.Laddr.Port != 7000 {
		t.Errorf("wildcard row = %+v", l)
	}
}

func TestLibprocStructSizes(t *testing.T) {
	var si socketFDInfo
	checks := []struct {
		name      string
		got, want uintptr
	}{
		{"proc_fdinfo", unsafe.Sizeof(procFDInfo{}), 8},
		{"proc_fileinfo", unsafe.Sizeof(procFileInfo{}), 24},
		{"vinfo_stat", unsafe.Sizeof(vinfoStat{}), 136},
		{"in_sockinfo", unsafe.Sizeof(inSockInfo{}), 80},
		{"tcp_sockinfo", unsafe.Sizeof(tcpSockInfo{}), 120},
		{"socket_info", unsafe.Sizeof(socketInfo{}), 768},
		{"socket_fdinfo", unsafe.Sizeof(si), 792},
		{"socket_info offset", unsafe.Offsetof(si.Psi), 24},
		{"soi_proto offset", unsafe.Offsetof(si.Psi.Proto), 240},
		{"insi_laddr offset", unsafe.Offsetof(inSockInfo{}.LAddr), 48},
		{"tcpsi_state offset", unsafe.Offsetof(tcpSockInfo{}.State), 80},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", c.name, c.got, c.want)
		}
	}
}

func findConn(conns []gnet.ConnectionStat, pid int32, port uint32, status string) *gnet.ConnectionStat {
	for i, c := range conns {
		if c.Pid == pid && c.Laddr.Port == port && c.Status == status && c.Type == sockStream {
			return &conns[i]
		}
	}
	return nil
}

func TestLibprocSeesOwnListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := uint32(ln.Addr().(*net.TCPAddr).Port)
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	cl, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	defer func() { (<-accepted).Close() }()

	conns, err := libprocConnections(context.Background(), 100000)
	if err != nil {
		t.Fatal(err)
	}
	pid := int32(os.Getpid())
	l := findConn(conns, pid, port, "LISTEN")
	if l == nil {
		t.Fatalf("own listener on port %d not found in %d sockets", port, len(conns))
	}
	if l.Laddr.IP != "127.0.0.1" || l.Family != afInet {
		t.Errorf("listener = %+v", l)
	}
	cport := uint32(cl.LocalAddr().(*net.TCPAddr).Port)
	e := findConn(conns, pid, cport, "ESTABLISHED")
	if e == nil || e.Raddr.Port != port {
		t.Errorf("client socket = %+v, want remote port %d", e, port)
	}
}

func TestLibprocHonorsMaxAndContext(t *testing.T) {
	conns, err := libprocConnections(context.Background(), 1)
	if err != nil || len(conns) > 1 {
		t.Errorf("max 1: %d rows, %v", len(conns), err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := libprocConnections(ctx, 10); err != context.Canceled {
		t.Errorf("cancelled ctx: err = %v", err)
	}
}

func TestLsofSeesOwnListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := uint32(ln.Addr().(*net.TCPAddr).Port)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conns, err := lsofConnections(ctx)
	if err != nil {
		t.Skipf("lsof unavailable: %v", err)
	}
	if findConn(conns, int32(os.Getpid()), port, "LISTEN") == nil {
		t.Errorf("own listener on port %d not found in %d sockets", port, len(conns))
	}
}

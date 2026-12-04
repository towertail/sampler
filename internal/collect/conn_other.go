//go:build !darwin

package collect

import (
	"context"

	"github.com/shirou/gopsutil/v4/net"
)

// connections lists the TCP and UDP sockets, IPv4 and IPv6. Linux and
// Windows stop at maxConn. When that call fails, the plain call runs.
func connections(ctx context.Context, maxConn int) ([]net.ConnectionStat, error) {
	conns, err := net.ConnectionsMaxWithContext(ctx, "inet", maxConn)
	if err != nil || len(conns) == 0 {
		return net.ConnectionsWithContext(ctx, "inet")
	}
	return conns, nil
}

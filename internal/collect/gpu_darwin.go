//go:build darwin

package collect

import (
	"context"
	"os/exec"
	"time"
)

// ioregTimeout limits one read. Two reads must stay well under the
// 3 s wait of the procs collector.
const ioregTimeout = time.Second

// ioregGPU reads the GPU user clients from the IORegistry with ioreg. The
// sampler has no cgo, so it cannot call IOKit.
type ioregGPU struct {
	run     func(ctx context.Context) ([]byte, error)
	timeout time.Duration
}

func newGPUReader() gpuReader {
	return &ioregGPU{run: runIOReg, timeout: ioregTimeout}
}

func runIOReg(ctx context.Context) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-a", "-l", "-r", "-d", "2", "-c", "IOAccelerator")
	cmd.WaitDelay = 200 * time.Millisecond
	return cmd.Output()
}

func (g *ioregGPU) ReadGPU() ([]gpuClient, error) {
	ctx, cancel := context.WithTimeout(context.Background(), g.timeout)
	defer cancel()
	out, err := g.run(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return parseIORegGPU(out)
}

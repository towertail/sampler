//go:build darwin

package collect

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestIORegGPULive(t *testing.T) {
	clients, err := newGPUReader().ReadGPU()
	if err != nil {
		t.Fatal(err)
	}
	if len(clients) == 0 {
		t.Skip("no GPU client (VM or CI)")
	}
	for _, c := range clients {
		if c.PID <= 0 {
			t.Errorf("client %d has pid %d", c.ID, c.PID)
		}
	}
}

func TestIORegGPUTimeout(t *testing.T) {
	g := &ioregGPU{
		run: func(ctx context.Context) ([]byte, error) {
			<-ctx.Done()
			return nil, errors.New("killed")
		},
		timeout: 20 * time.Millisecond,
	}
	if _, err := g.ReadGPU(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
}

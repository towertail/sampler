//go:build !darwin

package collect

import (
	"context"
	"errors"
	"time"
)

// NFSLog is the kernel log reader. Only macOS has one.
type NFSLog struct{}

// StartNFSLog gives errors.ErrUnsupported.
func StartNFSLog(ctx context.Context, sink NFSLogSink) (*NFSLog, error) {
	return nil, errors.ErrUnsupported
}

func (l *NFSLog) Stop() {}

// ReadNFSLog gives errors.ErrUnsupported.
func ReadNFSLog(ctx context.Context, since time.Time, sink NFSLogSink) (time.Time, error) {
	return time.Time{}, errors.ErrUnsupported
}

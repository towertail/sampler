package push

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	// maxResultGzip is the server limit for the result PUT body.
	maxResultGzip = 16 << 20
	// resultRetries is the number of PUT retries after the first attempt.
	resultRetries = 3
)

// resultClient sends the lines and the result of a job to the server. All
// job runners share one.
type resultClient struct {
	endpoint, token string
	client          *http.Client
	// backoff is the wait before the first retry. It doubles for each retry.
	backoff time.Duration
	stderr  io.Writer
}

func newResultClient(cfg Config, client *http.Client, stderr io.Writer) *resultClient {
	return &resultClient{endpoint: cfg.Endpoint, token: cfg.Token, client: client, backoff: time.Second, stderr: stderr}
}

// put gzips body in memory and PUTs it to path. It retries network
// errors, 429 and 5xx resultRetries times with backoff.
func (c *resultClient) put(ctx context.Context, path string, body []byte) error {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(body); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	if buf.Len() > maxResultGzip {
		return fmt.Errorf("the result is %d bytes after gzip, more than 16 MiB", buf.Len())
	}
	zipped := buf.Bytes()

	wait := c.backoff
	var err error
	for attempt := 0; attempt <= resultRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			wait *= 2
		}
		var retry bool
		retry, err = c.putOnce(ctx, path, zipped)
		if err == nil || !retry {
			return err
		}
		fmt.Fprintf(c.stderr, "push: PUT %s: result attempt %d: %v\n", path, attempt+1, err)
	}
	return err
}

// putOnce sends the body one time. It returns true when a retry can help.
func (c *resultClient) putOnce(ctx context.Context, path string, body []byte) (bool, error) {
	req, err := c.request(ctx, http.MethodPut, path, body)
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := c.client.Do(req)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode < 300:
		return false, nil
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return true, fmt.Errorf("result: server %d", resp.StatusCode)
	default:
		return false, fmt.Errorf("result: server %d", resp.StatusCode)
	}
}

// request makes a request with a JSON body and the sampler token.
func (c *resultClient) request(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, joinURL(c.endpoint, path), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

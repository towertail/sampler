package cleanup

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// ErrPlan means that the plan of the account has no cleanup (HTTP 402).
var ErrPlan = errors.New("the plan of this account does not include cleanup")

// TrustClient asks the server for the key of a pairing.
type TrustClient struct {
	endpoint, token string
	client          *http.Client
}

// NewTrustClient returns a client for the server at endpoint.
func NewTrustClient(endpoint, token string, insecure bool) *TrustClient {
	return &TrustClient{
		endpoint: strings.TrimRight(endpoint, "/"),
		token:    token,
		client: &http.Client{
			Timeout:   30 * time.Second,
			Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}},
		},
	}
}

// Start opens a pairing: POST /v1/sampler/cleanup-trust.
func (c *TrustClient) Start(ctx context.Context, name, machineID string) (schema.CleanupTrustStartResponse, error) {
	var out schema.CleanupTrustStartResponse
	body, _ := json.Marshal(schema.CleanupTrustStart{Name: name, MachineID: machineID})
	err := c.do(ctx, http.MethodPost, "/v1/sampler/cleanup-trust", body, &out)
	return out, err
}

// Poll reads a pairing: GET /v1/sampler/cleanup-trust/{id}.
func (c *TrustClient) Poll(ctx context.Context, pairingID string) (schema.CleanupTrustPoll, error) {
	var out schema.CleanupTrustPoll
	err := c.do(ctx, http.MethodGet, "/v1/sampler/cleanup-trust/"+url.PathEscape(pairingID), nil, &out)
	return out, err
}

func (c *TrustClient) do(ctx context.Context, method, path string, body []byte, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusPaymentRequired:
		return ErrPlan
	case resp.StatusCode >= 300:
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("server %d: %s", resp.StatusCode, SafeText(strings.TrimSpace(string(msg))))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(out)
}

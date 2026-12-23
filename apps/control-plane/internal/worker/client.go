// Package worker runs leased Sessions using an authenticated runner transport.
package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Client uses the worker's workload-authenticated HTTP client for every call.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func (c Client) post(ctx context.Context, path string, in, out any) error {
	var body []byte
	var err error
	if in != nil {
		body, err = json.Marshal(in)
		if err != nil {
			return err
		}
	}
	endpoint := strings.TrimRight(c.BaseURL, "/") + "/v1/worker/sessions/" + path
	// Only uploads and finishes have stable retry identities. A second claim
	// after a lost response could lease another Session.
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.HTTP.Do(req)
		if err == nil {
			err = decode(resp, out)
			if err == nil || resp.StatusCode >= 400 && resp.StatusCode < 500 {
				return err
			}
		}
		if attempt >= 2 || (!strings.HasSuffix(path, "/events") && !strings.HasSuffix(path, "/finish")) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 200 * time.Millisecond):
		}
	}
}

func decode(resp *http.Response, out any) error {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Error responses may contain request data or credentials.
		return fmt.Errorf("Session request returned HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&struct {
		Data any `json:"data"`
	}{out})
}

func (c Client) Claim(ctx context.Context) (*w.ClaimedSession, error) {
	var result w.ClaimResult
	if err := c.post(ctx, "claim", nil, &result); err != nil {
		return nil, err
	}
	return result.Session, nil
}

func (c Client) Statuses(ctx context.Context, ids []string) ([]w.WorkerStatus, error) {
	var result w.StatusResult
	err := c.post(ctx, "status", w.StatusQuery{IDs: ids}, &result)
	return result.Sessions, err
}

func (c Client) credentials(ctx context.Context, id string) (w.SessionCredentials, error) {
	var result w.SessionCredentials
	err := c.post(ctx, url.PathEscape(id)+"/credentials", nil, &result)
	return result, err
}

func (c Client) upload(ctx context.Context, id string, batch []w.WorkerEvent) error {
	return c.post(ctx, url.PathEscape(id)+"/events", w.EventBatch{Events: batch}, &w.WorkerStatus{})
}

func (c Client) finish(ctx context.Context, id string, result w.FinishSession) error {
	return c.post(ctx, url.PathEscape(id)+"/finish", result, &w.WorkerStatus{})
}

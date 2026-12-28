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

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/controlplane"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	claimPath = "claim"
	// maxOutage is how long a Session's requests are retried while the control
	// plane is away, such as during its upgrade. It is as long as a lease lasts
	// by default, after which the Session has failed anyway.
	maxOutage = 90 * time.Second
	// attemptTimeout bounds one request, the largest being a full event batch.
	attemptTimeout = 30 * time.Second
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
	giveUp := time.Now().Add(maxOutage)
	for delay := 200 * time.Millisecond; ; delay = min(2*delay, 5*time.Second) {
		refused, err := c.attempt(ctx, endpoint, body, out)
		// A second claim after a lost response could lease another Session.
		if err == nil || refused || path == claimPath || time.Now().After(giveUp) {
			return err
		}
		if !sleep(ctx, delay) {
			return ctx.Err()
		}
	}
}

// attempt sends the request once. It reports whether the control plane refused
// it, so that sending it again cannot help.
func (c Client) attempt(ctx context.Context, endpoint string, body []byte, out any) (refused bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return false, err
	}
	return resp.StatusCode >= 400 && resp.StatusCode < 500, decode(resp, out)
}

// repositoryPermissionError means that Ivaldi's App lacks a permission on the
// Session's repositories. It says which.
type repositoryPermissionError struct{ detail string }

func (e *repositoryPermissionError) Error() string { return e.detail }

func decode(resp *http.Response, out any) error {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var problem struct{ Type, Detail string }
		if controlplane.IsProblem(resp) && json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&problem) == nil &&
			problem.Type == w.ProblemRepositoryPermission {
			return &repositoryPermissionError{problem.Detail}
		}
		// Error responses may contain request data or credentials.
		return fmt.Errorf("Session request returned HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&struct {
		Data any `json:"data"`
	}{out})
}

func (c Client) Claim(ctx context.Context) (*w.ClaimedSession, error) {
	var result w.ClaimResult
	if err := c.post(ctx, claimPath, nil, &result); err != nil {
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

func (c Client) upload(ctx context.Context, id string, batch w.EventBatch) error {
	return c.post(ctx, url.PathEscape(id)+"/events", batch, &w.WorkerStatus{})
}

func (c Client) finish(ctx context.Context, id string, result w.FinishSession) error {
	return c.post(ctx, url.PathEscape(id)+"/finish", result, &w.WorkerStatus{})
}

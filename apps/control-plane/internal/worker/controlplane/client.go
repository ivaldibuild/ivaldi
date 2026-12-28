package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	// requestTimeout bounds a request that the control plane answers at once.
	requestTimeout = 15 * time.Second
	// maxResponseBytes fits a full inbox batch: 100 messages of 64 KiB.
	maxResponseBytes = 8 << 20
)

type client struct {
	baseURL string
	http    *http.Client
}

// New returns a Client for the control plane at baseURL. httpClient must add
// the worker's credential for every call but Redeem.
func New(baseURL string, httpClient *http.Client) Client {
	return &client{baseURL: strings.TrimRight(baseURL, "/") + "/v1", http: httpClient}
}

func (c *client) Redeem(ctx context.Context, token string) (w.EnrolledWorker, error) {
	var out w.EnrolledWorker
	err := c.do(ctx, http.MethodPost, "/worker/enrolments/redeem", w.RedeemEnrolment{Token: token}, &out, requestTimeout)
	if err == nil && (out.WorkloadToken == "" || out.CredentialID == "") {
		return out, fmt.Errorf("the enrolment response carries no credential")
	}
	return out, err
}

func (c *client) Renew(ctx context.Context) (w.WorkerCredential, error) {
	var out w.WorkerCredential
	err := c.do(ctx, http.MethodPost, "/worker/credentials/renew", nil, &out, requestTimeout)
	if err == nil && (out.WorkloadToken == "" || out.CredentialID == "") {
		return out, fmt.Errorf("the renewal response carries no credential")
	}
	return out, err
}

// poolKeysTimeout covers minting a credential for each of several stores.
const poolKeysTimeout = 45 * time.Second

func (c *client) PoolKeys(ctx context.Context) (w.PoolKeys, error) {
	var out w.PoolKeys
	err := c.do(ctx, http.MethodPost, "/runner/pool-keys", nil, &out, poolKeysTimeout)
	return out, err
}

func (c *client) Heartbeat(ctx context.Context, h w.Heartbeat) (w.RunnerIntervals, error) {
	var out w.RunnerIntervals
	err := c.do(ctx, http.MethodPost, "/runner/heartbeat", h, &out, requestTimeout)
	return out, err
}

func (c *client) ReportModels(ctx context.Context, report w.ModelsReport) error {
	return c.do(ctx, http.MethodPost, "/runner/models", report, nil, requestTimeout)
}

func (c *client) Poll(ctx context.Context, after int64, wait time.Duration) ([]w.Message, error) {
	query := url.Values{"after": {strconv.FormatInt(after, 10)}, "wait": {wait.String()}}
	var out []w.Message
	err := c.do(ctx, http.MethodGet, "/runner/inbox?"+query.Encode(), nil, &out, wait+requestTimeout)
	return out, err
}

func (c *client) do(ctx context.Context, method, path string, in, out any, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		encoded, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	limited := io.LimitReader(resp.Body, maxResponseBytes)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		status := &StatusError{Status: resp.StatusCode, FromControlPlane: IsProblem(resp)}
		if status.FromControlPlane {
			var problem struct {
				Detail string `json:"detail"`
			}
			// The status alone is enough when the document cannot be read.
			_ = json.NewDecoder(limited).Decode(&problem)
			status.Detail = problem.Detail
		}
		return status
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(limited).Decode(&struct {
		Data any `json:"data"`
	}{out}); err != nil {
		return fmt.Errorf("decode the control plane's response: %w", err)
	}
	return nil
}

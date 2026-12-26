package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

const (
	tokenPath         = "/oauth/token"
	grantExchange     = "urn:ietf:params:oauth:grant-type:token-exchange"
	accessTokenType   = "urn:ietf:params:oauth:token-type:access_token"
	maxAnswerBytes    = 4 << 20
	callTimeout       = time.Minute // opening a pull request waits for the provider
	tokenExpiryMargin = 30 * time.Second
)

var (
	// errSessionRefused means the control plane no longer accepts the
	// Session's token, because the Session ended or lost its access.
	errSessionRefused = errors.New("this Session has ended, or may no longer use Ivaldi's tools")
	errUnavailable    = errors.New("Ivaldi is not available at the moment: try again shortly")
)

// refusal is the control plane's reason for refusing a call, for the model to
// read.
type refusal struct{ detail string }

func (r *refusal) Error() string { return r.detail }

// controlPlane calls the control plane's API as a Session. It never sends the
// Session's own token there. It trades that token, as the gateway's platform
// workload, for one that only the API accepts.
type controlPlane struct {
	baseURL string
	signer  identity.WorkloadKeySigner
	http    *http.Client
	now     func() time.Time

	mu     sync.Mutex
	traded map[[sha256.Size]byte]tradedToken
}

type tradedToken struct {
	value   string
	expires time.Time
}

func newControlPlane(baseURL string, signer identity.WorkloadKeySigner) *controlPlane {
	return &controlPlane{
		baseURL: baseURL,
		signer:  signer,
		http:    &http.Client{Timeout: callTimeout},
		now:     time.Now,
		traded:  map[[sha256.Size]byte]tradedToken{},
	}
}

// call sends a request as the Session whose token is sessionToken, and returns
// the answer's data.
func (c *controlPlane) call(ctx context.Context, sessionToken, method, path string, body any) (json.RawMessage, error) {
	token, err := c.exchange(ctx, sessionToken)
	if err != nil {
		return nil, err
	}
	var content io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode the request: %w", err)
		}
		content = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, content)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUnavailable, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	status, answer, err := c.do(req)
	if err != nil {
		return nil, err
	}
	switch {
	case status == http.StatusOK || status == http.StatusCreated:
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(answer, &envelope); err != nil {
			return nil, fmt.Errorf("%w: %w", errUnavailable, err)
		}
		return envelope.Data, nil
	case status == http.StatusUnauthorized:
		return nil, errSessionRefused
	case status >= 400 && status < 500:
		var problem struct {
			Title  string `json:"title"`
			Detail string `json:"detail"`
			Errors []struct {
				Message  string `json:"message"`
				Location string `json:"location"`
			} `json:"errors"`
		}
		if json.Unmarshal(answer, &problem) != nil || problem.Title+problem.Detail == "" {
			break // a proxy answered, not the control plane
		}
		detail := problem.Detail
		if detail == "" {
			detail = problem.Title
		}
		for _, e := range problem.Errors {
			detail += fmt.Sprintf("; %s: %s", strings.TrimPrefix(e.Location, "body."), e.Message)
		}
		return nil, &refusal{detail}
	}
	return nil, fmt.Errorf("%w: the control plane answered %d", errUnavailable, status)
}

// exchange returns the token traded for sessionToken, from the cache until
// shortly before it expires.
func (c *controlPlane) exchange(ctx context.Context, sessionToken string) (string, error) {
	key := sha256.Sum256([]byte(sessionToken))
	c.mu.Lock()
	for k, t := range c.traded {
		if !c.now().Before(t.expires) {
			delete(c.traded, k)
		}
	}
	cached, ok := c.traded[key]
	c.mu.Unlock()
	if ok {
		return cached.value, nil
	}

	assertion, err := c.signer.Sign(identity.AudienceControlPlane)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errUnavailable, err)
	}
	form := url.Values{
		"grant_type":         {grantExchange},
		"subject_token":      {sessionToken},
		"subject_token_type": {accessTokenType},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+tokenPath, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("%w: %w", errUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+assertion)
	req.Header.Set(identity.CredentialHeader, identity.CredentialHeaderWorkloadKey)
	asked := c.now()
	status, answer, err := c.do(req)
	if err != nil {
		return "", err
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal(answer, &out); err != nil {
		return "", fmt.Errorf("%w: the token endpoint answered %d", errUnavailable, status)
	}
	if out.Error == "invalid_grant" {
		return "", errSessionRefused
	}
	if status != http.StatusOK || out.AccessToken == "" {
		return "", fmt.Errorf("%w: the token endpoint answered %d %s", errUnavailable, status, out.Error)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.traded[key] = tradedToken{
		value:   out.AccessToken,
		expires: asked.Add(time.Duration(out.ExpiresIn)*time.Second - tokenExpiryMargin),
	}
	return out.AccessToken, nil
}

func (c *controlPlane) do(req *http.Request) (int, []byte, error) {
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", errUnavailable, err)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, maxAnswerBytes))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", errUnavailable, err)
	}
	return res.StatusCode, answer, nil
}

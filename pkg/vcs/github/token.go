package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// tokenRefreshMargin renews an installation token this long before it expires.
const tokenRefreshMargin = time.Minute

type installationToken struct {
	value     string
	expiresAt time.Time
}

type tokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

func parsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("github: the app private key is not PEM")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("github: parse the app private key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("github: the app private key is not RSA")
	}
	return key, nil
}

// installationToken returns a cached token for the installation, or mints one.
func (c *Client) installationToken(ctx context.Context, installationID string) (string, error) {
	c.mu.Lock()
	token, ok := c.tokens[installationID]
	c.mu.Unlock()
	if ok && time.Until(token.expiresAt) > tokenRefreshMargin {
		return token.value, nil
	}

	jwt, err := c.jwt()
	if err != nil {
		return "", err
	}
	path := c.apiURL + "/app/installations/" + url.PathEscape(installationID) + "/access_tokens"
	var body tokenResponse
	if err := c.do(ctx, http.MethodPost, jwt, nil, path, &body); err != nil {
		return "", err
	}
	expiresAt := time.Now().Add(55 * time.Minute)
	if body.ExpiresAt != "" {
		parsed, err := time.Parse(time.RFC3339, body.ExpiresAt)
		if err != nil {
			return "", fmt.Errorf("github: parse the installation token expiry: %w", err)
		}
		expiresAt = parsed
	}
	c.mu.Lock()
	c.tokens[installationID] = installationToken{value: body.Token, expiresAt: expiresAt}
	c.mu.Unlock()
	return body.Token, nil
}

// jwt signs the short-lived token GitHub accepts for app-level calls.
func (c *Client) jwt() (string, error) {
	now := time.Now()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": c.appID,
	})
	if err != nil {
		return "", fmt.Errorf("github: encode the app JWT: %w", err)
	}
	payload := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(payload))
	signature, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("github: sign the app JWT: %w", err)
	}
	return payload + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

// ScopedInstallationToken mints a fresh repository-limited token. Never read
// or populate the installation-wide cache with a Session credential.
func (c *Client) ScopedInstallationToken(ctx context.Context, at vcs.Endpoint, repositoryIDs []string) (string, time.Time, error) {
	if err := c.checkEndpoint(at); err != nil {
		return "", time.Time{}, err
	}
	if len(repositoryIDs) == 0 {
		return "", time.Time{}, fmt.Errorf("github: a scoped token requires repositories")
	}
	ids := make([]int64, len(repositoryIDs))
	for i, id := range repositoryIDs {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil || n <= 0 {
			return "", time.Time{}, fmt.Errorf("github: invalid repository ID")
		}
		ids[i] = n
	}
	body, err := json.Marshal(map[string]any{"repository_ids": ids, "permissions": map[string]string{"contents": "write", "pull_requests": "read"}})
	if err != nil {
		return "", time.Time{}, err
	}
	jwt, err := c.jwt()
	if err != nil {
		return "", time.Time{}, err
	}
	path := c.apiURL + "/app/installations/" + url.PathEscape(at.InstallationID) + "/access_tokens"
	res, err := c.doRequest(ctx, http.MethodPost, jwt, body, path)
	if err != nil {
		return "", time.Time{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnprocessableEntity {
		return "", time.Time{}, c.explainRefusedScope(ctx, jwt, at.InstallationID)
	}
	var token tokenResponse
	if err := decodeResponse(res, &token); err != nil {
		return "", time.Time{}, err
	}
	expires, err := time.Parse(time.RFC3339, token.ExpiresAt)
	if err != nil || token.Token == "" || time.Until(expires) <= 0 || time.Until(expires) > time.Hour {
		return "", time.Time{}, fmt.Errorf("github: invalid scoped token or expiry")
	}
	return token.Token, expires, nil
}

// explainRefusedScope says why GitHub answered 422 to a scoped token: the
// installation lacks a permission the token asks for, or cannot reach one of
// the repositories.
func (c *Client) explainRefusedScope(ctx context.Context, jwt, installationID string) error {
	var installation struct {
		Permissions struct {
			Contents     string `json:"contents"`
			PullRequests string `json:"pull_requests"`
		} `json:"permissions"`
	}
	if err := c.get(ctx, jwt, c.apiURL+"/app/installations/"+url.PathEscape(installationID), &installation); err != nil {
		return fmt.Errorf("github: read the installation's permissions: %w", err)
	}
	granted := installation.Permissions
	if granted.Contents == "write" && granted.PullRequests != "" {
		return fmt.Errorf("%w: the installation cannot reach every repository", vcs.ErrNotFound)
	}
	// Sessions also open pull requests, with another token, so a person who
	// changes the App is told about that permission too.
	refused := &vcs.PermissionError{}
	if granted.Contents != "write" {
		refused.Missing = append(refused.Missing, "Contents: Read and write")
	}
	if granted.PullRequests != "write" {
		refused.Missing = append(refused.Missing, "Pull requests: Read and write")
	}
	return refused
}

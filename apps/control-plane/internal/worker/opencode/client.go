package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
)

const (
	requestTimeout = 30 * time.Second
	// maxAttempts outlasts a moment without an answer. Reconnecting to the
	// sandbox is not counted here: dialing waits for it.
	maxAttempts = 10
	// maxResponse bounds what code in the sandbox can make the worker hold.
	maxResponse = 32 << 20
)

// client calls OpenCode's API through the sandbox's SSH connection.
type client struct {
	http     *http.Client
	password string
	sandbox  sandbox.Sandbox
	process  sandbox.ProcessID
}

func newClient(sb sandbox.Sandbox, process sandbox.ProcessID, port int, password string) *client {
	return &client{
		password: password,
		sandbox:  sb,
		process:  process,
		http: &http.Client{
			Transport: &http.Transport{
				DialContext:     func(ctx context.Context, _, _ string) (net.Conn, error) { return sb.Dial(ctx, port) },
				IdleConnTimeout: requestTimeout,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (c *client) get(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

func (c *client) post(ctx context.Context, path string, in any) error {
	return c.do(ctx, http.MethodPost, path, in, nil)
}

// do retries when no answer came. Every call here may be repeated: what is
// created carries an ID that OpenCode recognizes.
func (c *client) do(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	for attempt := 1; ; attempt++ {
		again, err := c.once(ctx, method, path, body, out)
		if err == nil || !again {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if code, running := c.sandbox.ExitCode(ctx, c.process); running == nil {
			return fmt.Errorf("opencode exited with code %d", code)
		}
		if attempt == maxAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// once reports whether trying again may help.
func (c *client) once(ctx context.Context, method, path string, body []byte, out any) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://opencode"+path, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.SetBasicAuth("opencode", c.password)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	switch {
	case err != nil:
		return true, err
	case len(data) > maxResponse:
		return false, errors.New("opencode's answer is too large")
	case resp.StatusCode >= 300:
		// The start of the body is enough to say what is wrong.
		detail := strings.ToValidUTF8(string(data[:min(len(data), 512)]), "")
		return resp.StatusCode >= 500, errors.New("opencode answered " + strconv.Itoa(resp.StatusCode) + ": " + detail)
	case out == nil:
		return false, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return false, fmt.Errorf("read opencode's answer to %s: %w", path, err)
	}
	return false, nil
}

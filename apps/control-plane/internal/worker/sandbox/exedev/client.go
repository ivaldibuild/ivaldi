package exedev

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
)

const (
	// DefaultAPIURL is exe.dev's API.
	DefaultAPIURL = "https://exe.dev"

	// maxAnswer bounds what is read of an answer.
	maxAnswer = 4 << 20
	// maxReason bounds what an error quotes of one.
	maxReason = 300
	// exitTrailer carries the exit code of a command run in a VM.
	exitTrailer = "X-Exe-Exit"
)

// client runs exe.dev's commands over HTTPS. A command's answer is JSON.
type client struct {
	url   string
	token func() (string, error)
	http  *http.Client
	// refused, unless nil, is called when exe.dev refuses the token.
	refused func()
	// retry is how long to wait before trying again what exe.dev cannot do yet.
	retry time.Duration
}

func newClient(apiURL string, token func() (string, error)) (*client, error) {
	u, err := url.Parse(apiURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("exe.dev: %q is not an absolute URL", apiURL)
	}
	return &client{
		url:   u.JoinPath("exec").String(),
		token: token,
		// The token goes to this address and to no other.
		http:  &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		retry: time.Second,
	}, nil
}

// apiError is a command that exe.dev refused or that failed.
type apiError struct {
	Status  int
	Code    string
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("exe.dev answered %d: %s", e.Status, cmp.Or(e.Message, "no reason given"))
}

// Is reports a token that exe.dev refused, or that may not run the command, as
// sandbox.ErrKeyRefused.
func (e *apiError) Is(target error) bool {
	return target == sandbox.ErrKeyRefused &&
		(e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden)
}

// run runs one command and decodes its answer into out, unless out is nil.
func (c *client) run(ctx context.Context, out any, words ...string) error {
	body, _, err := c.send(ctx, words)
	if err != nil {
		return err
	}
	answer, err := parse(body)
	if err != nil || out == nil {
		return err
	}
	if answer == nil {
		return fmt.Errorf("exe.dev answered %s without a result", words[0])
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("read exe.dev's answer to %s: %w", words[0], err)
	}
	return nil
}

// inVM runs a shell command in a VM, once the VM takes commands, and returns
// its output, with standard error mixed in.
func (c *client) inVM(ctx context.Context, vm, command string) (string, error) {
	for {
		body, trailer, err := c.send(ctx, []string{"ssh", vm, command})
		if failure, ok := errors.AsType[*apiError](err); ok && failure.Code == "vm_unreachable" {
			if waitErr := wait(ctx, c.retry); waitErr != nil {
				return "", errors.Join(waitErr, err)
			}
			continue
		}
		if err != nil {
			return "", err
		}
		if exit := trailer.Get(exitTrailer); exit != "0" {
			return "", fmt.Errorf("exit code %q: %s", exit, shorten(string(body)))
		}
		return string(body), nil
	}
}

// send posts a command line and returns the answer to one that succeeded. A
// command that exe.dev's rate limit refused did not run, and is sent again.
func (c *client) send(ctx context.Context, words []string) ([]byte, http.Header, error) {
	quoted := make([]string, len(words))
	for i, word := range words {
		quoted[i] = quote(word)
	}
	line := strings.Join(quoted, " ")
	for {
		token, err := c.token()
		if err != nil {
			return nil, nil, fmt.Errorf("read the exe.dev token: %w", err)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, strings.NewReader(line))
		if err != nil {
			return nil, nil, err
		}
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := c.http.Do(request)
		if err != nil {
			return nil, nil, err
		}
		body, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
		_ = response.Body.Close()
		if err != nil {
			return nil, nil, fmt.Errorf("read exe.dev's answer: %w", err)
		}
		if response.StatusCode == http.StatusTooManyRequests {
			seconds, _ := strconv.Atoi(response.Header.Get("Retry-After"))
			if err := wait(ctx, max(c.retry, time.Duration(seconds)*time.Second)); err != nil {
				return nil, nil, errors.Join(err, refusal(response.StatusCode, body))
			}
			continue
		}
		if response.StatusCode/100 != 2 {
			err := refusal(response.StatusCode, body)
			if c.refused != nil && errors.Is(err, sandbox.ErrKeyRefused) {
				c.refused()
			}
			return nil, nil, err
		}
		return body, response.Trailer, nil
	}
}

func refusal(status int, body []byte) error {
	var answer struct{ Code, Error string }
	if json.Unmarshal(body, &answer) != nil || answer.Error == "" {
		answer.Error = string(body)
	}
	return &apiError{Status: status, Code: answer.Code, Message: shorten(answer.Error)}
}

// parse returns the result in an answer, or nil if there is none. A command
// can also succeed over HTTP and report its failure as a document that holds
// only an error, beside a result or alone.
func parse(body []byte) (json.RawMessage, error) {
	var result json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(body))
	for {
		var document json.RawMessage
		if err := decoder.Decode(&document); errors.Is(err, io.EOF) {
			return result, nil
		} else if err != nil {
			return nil, fmt.Errorf("exe.dev's answer is not JSON: %s", shorten(string(body)))
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(document, &fields) == nil && len(fields) == 1 && fields["error"] != nil {
			return nil, refusal(http.StatusOK, document)
		}
		if result == nil {
			result = document
		}
	}
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxReason {
		return strings.ToValidUTF8(s[:maxReason], "") + "…"
	}
	return s
}

// plain is a word that needs no quotes in a command line.
var plain = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// quote makes s one word of a command line, as exe.dev and shells read it.
func quote(s string) string {
	if plain.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

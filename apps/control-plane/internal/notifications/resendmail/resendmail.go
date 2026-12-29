// Package resendmail sends notifications' emails through Resend's HTTPS API,
// implementing notifications.Mailer for hosts that block SMTP.
package resendmail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/notifications"
	"github.com/ivaldibuild/ivaldi/pkg/email"
)

const (
	apiURL = "https://api.resend.com"
	// timeout bounds one message, its retries included.
	timeout = 30 * time.Second
	// maxAttempts is how often one message is tried while Resend answers
	// that requests come too fast.
	maxAttempts = 3
	// defaultWait is how long to wait for the rate limit, which counts
	// requests per second, when the answer does not say.
	defaultWait = time.Second
	// maxAnswer bounds how much of an answer is read.
	maxAnswer = 64 << 10
)

// The names Resend gives the errors handled apart from the rest.
const (
	rateLimited   = "rate_limit_exceeded"
	keyUsedBefore = "invalid_idempotent_request"
)

// Config says how to send.
type Config struct {
	// APIKey is a Resend API key. One that may only send is enough.
	APIKey string
	// From is the sender, such as "Ivaldi <ivaldi@example.com>". Its domain
	// must be verified in Resend.
	From string
}

type mailer struct {
	cfg    Config
	url    string
	client *http.Client
}

// New returns a Mailer that sends through Resend, or an error when cfg is
// not usable.
func New(cfg Config) (notifications.Mailer, error) {
	return newMailer(cfg, apiURL)
}

func newMailer(cfg Config, url string) (*mailer, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("resend needs an API key")
	}
	if _, err := mail.ParseAddress(cfg.From); err != nil {
		return nil, fmt.Errorf("resend sender %q: %w", cfg.From, err)
	}
	return &mailer{cfg: cfg, url: url + "/emails", client: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// sendRequest is the body of POST /emails.
type sendRequest struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
}

// refusal is Resend's answer when it does not send a message.
type refusal struct {
	status     int
	retryAfter time.Duration
	Name       string `json:"name"`
	Message    string `json:"message"`
}

func (r *refusal) Error() string {
	if r.Name == "" {
		return fmt.Sprintf("resend answered %d", r.status)
	}
	return fmt.Sprintf("resend answered %d %s: %s", r.status, r.Name, r.Message)
}

func (m *mailer) Send(ctx context.Context, msg notifications.Message) error {
	if !email.Valid(msg.To) {
		return fmt.Errorf("send email: %q is not an email address", msg.To)
	}
	body, err := json.Marshal(sendRequest{
		From:    m.cfg.From,
		To:      []string{msg.To},
		Subject: strings.Join(strings.Fields(msg.Subject), " "),
		Text:    msg.Body,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for attempt := 1; ; attempt++ {
		err := m.post(ctx, body, msg.IdempotencyKey)
		var refused *refusal
		if !errors.As(err, &refused) {
			return err
		}
		if refused.Name == keyUsedBefore {
			// Resend already sent this message, with other content, such as
			// the sender before it was reconfigured.
			return nil
		}
		// A spent daily or monthly quota is a 429 too, but waiting does not
		// help it.
		if refused.Name != rateLimited || attempt == maxAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(refused.retryAfter):
		}
	}
}

// post asks Resend to send the message once. A *refusal is its answer when
// it does not.
func (m *mailer) post(ctx context.Context, body []byte, idempotencyKey string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	// Resend refuses a request without one.
	req.Header.Set("User-Agent", "ivaldi")
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("resend: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	refused := &refusal{}
	// A proxy's answer may not be JSON; the status alone then says enough.
	if json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(refused) != nil {
		refused = &refusal{}
	}
	refused.status = resp.StatusCode
	refused.retryAfter = defaultWait
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
		refused.retryAfter = time.Duration(s) * time.Second
	}
	return refused
}

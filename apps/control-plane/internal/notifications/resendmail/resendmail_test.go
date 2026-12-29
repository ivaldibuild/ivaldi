package resendmail

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/notifications"
)

var message = notifications.Message{
	To:             "grace@example.com",
	Subject:        "Approval needed: Deploy api\r\nto Production",
	Body:           "Waiting for your approval\n\nhttps://ivaldi.example.com/approvals/apr_1",
	IdempotencyKey: "ntf_1",
}

type answer struct {
	status int
	body   string
}

// send sends message to a stand-in for Resend that gives the answers in
// order, and returns the requests it got.
func send(t *testing.T, answers ...answer) ([]*http.Request, [][]byte, error) {
	t.Helper()
	var requests []*http.Request
	var bodies [][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		a := answers[min(len(requests), len(answers)-1)]
		requests, bodies = append(requests, r), append(bodies, b)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(a.status)
		io.WriteString(w, a.body)
	}))
	defer server.Close()
	m, err := newMailer(Config{APIKey: "re_secret", From: "Ivaldi <ivaldi@example.com>"}, server.URL)
	require.NoError(t, err)
	err = m.Send(context.Background(), message)
	return requests, bodies, err
}

func TestSendsAMessage(t *testing.T) {
	requests, bodies, err := send(t, answer{200, `{"id":"49a3999c"}`})
	require.NoError(t, err)
	require.Len(t, requests, 1)

	r := requests[0]
	assert.Equal(t, "POST /emails", r.Method+" "+r.URL.Path)
	assert.Equal(t, "Bearer re_secret", r.Header.Get("Authorization"))
	assert.Equal(t, "ntf_1", r.Header.Get("Idempotency-Key"))
	assert.NotEmpty(t, r.Header.Get("User-Agent"))
	var got map[string]any
	require.NoError(t, json.Unmarshal(bodies[0], &got))
	assert.Equal(t, map[string]any{
		"from":    "Ivaldi <ivaldi@example.com>",
		"to":      []any{"grace@example.com"},
		"subject": "Approval needed: Deploy api to Production",
		"text":    message.Body,
	}, got)
}

func TestAnswers(t *testing.T) {
	limited := answer{429, `{"statusCode":429,"name":"rate_limit_exceeded","message":"Too many requests."}`}
	tests := []struct {
		name     string
		answers  []answer
		requests int
		err      string
	}{
		{"waits for the rate limit", []answer{limited, {200, `{}`}}, 2, ""},
		{"gives up on the rate limit", []answer{limited}, maxAttempts, "rate_limit_exceeded"},
		{"does not wait for a spent quota", []answer{{429, `{"name":"daily_quota_exceeded","message":"You have exceeded your daily email sending quota."}`}}, 1, "daily_quota_exceeded"},
		{"says why it was refused", []answer{{403, `{"name":"validation_error","message":"The example.com domain is not verified."}`}}, 1, "resend answered 403 validation_error: The example.com domain is not verified."},
		{"an answer that is not Resend's", []answer{{502, `<html>`}}, 1, "resend answered 502"},
		{"already sent with other content", []answer{{409, `{"name":"invalid_idempotent_request","message":"used"}`}}, 1, ""},
		{"still being sent by another request", []answer{{409, `{"name":"concurrent_idempotent_requests","message":"in progress"}`}}, 1, "concurrent_idempotent_requests"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests, _, err := send(t, tt.answers...)
			assert.Len(t, requests, tt.requests)
			if tt.err == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tt.err)
			assert.NotContains(t, err.Error(), "re_secret")
		})
	}
}

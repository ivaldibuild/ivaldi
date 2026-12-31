package proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
)

// Personal tokens never authorize a general Anthropic API proxy. Keep the
// CLI's OAuth protocol headers and pin the destination, operation and model.
func (s *session) forwardSubscription(rw http.ResponseWriter, r *http.Request, path, token string) {
	if r.Method != http.MethodPost || (path != "v1/messages" && path != "v1/messages/count_tokens") ||
		(r.URL.RawQuery != "" && r.URL.RawQuery != "beta=true") || r.Header.Get("Content-Encoding") != "" {
		http.Error(rw, "only Claude Code model requests are allowed", http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, maxRepeatedBytes))
	if err != nil {
		http.Error(rw, "cannot read the Claude request within 32 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	if !matchesModel(body, s.Spec.Model) {
		http.Error(rw, "only the Session model is allowed", http.StatusForbidden)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	target, _ := url.Parse(config.AnthropicURL + "/" + path)
	target.RawQuery = r.URL.RawQuery
	s.forward(rw, r, target, func(h http.Header) {
		for name := range h {
			switch strings.ToLower(name) {
			case "anthropic-beta", "anthropic-version", "user-agent", "x-app", "accept", "x-client-request-id":
			default:
				delete(h, name)
			}
		}
		h.Set("Content-Type", "application/json")
		h.Set("Authorization", "Bearer "+token)
	}, s.transport)
}

// Reject ambiguous model fields without re-encoding the CLI's request. A
// struct decoder would accept duplicate and case-insensitive field names.
func matchesModel(body []byte, expected string) bool {
	// Claude Code sends [1m] as a context-1m beta header, leaving the base model in the body.
	expected = strings.TrimSuffix(expected, "[1m]")
	d := json.NewDecoder(bytes.NewReader(body))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	found := false
	var skip json.RawMessage
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return false
		}
		name, ok := key.(string)
		if !ok {
			return false
		}
		if strings.EqualFold(name, "model") {
			var model string
			if found || name != "model" || d.Decode(&model) != nil || "anthropic/"+model != expected {
				return false
			}
			found = true
		} else if d.Decode(&skip) != nil {
			return false
		}
	}
	end, err := d.Token()
	return found && err == nil && end == json.Delim('}') && d.Decode(&skip) == io.EOF
}

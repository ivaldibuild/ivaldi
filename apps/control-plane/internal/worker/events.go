package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ivaldibuild/ivaldi/pkg/redact"
)

const maxEventBytes = 64 * 1024

func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

// lastUTF8 returns the end of s, at most limit bytes of it.
func lastUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	start := len(s) - limit
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// PostgreSQL prints a space after each separator and expands exponent
// notation into decimal digits. Count separators in the decoded structure
// so punctuation inside strings does not reduce the output budget.
func jsonbExpansion(value any) int {
	extra := 0
	switch v := value.(type) {
	case map[string]any:
		extra = len(v) + max(0, len(v)-1)
		for _, child := range v {
			extra += jsonbExpansion(child)
		}
	case []any:
		extra = max(0, len(v)-1)
		for _, child := range v {
			extra += jsonbExpansion(child)
		}
	case json.Number:
		if i := strings.IndexAny(string(v), "eE"); i >= 0 {
			exp, err := strconv.ParseInt(string(v)[i+1:], 10, 32)
			if err != nil || exp > maxEventBytes || exp < -maxEventBytes {
				return maxEventBytes
			}
			extra = int(max(exp, -exp))
		}
	}
	return extra
}

// Mask before truncation so a cut cannot expose a credential prefix.
func eventBody(mask *redact.Masker, event Event) (json.RawMessage, error) {
	// Normalize typed tool payloads (including RawMessage) before walking
	// strings. Keep numbers intact when serializing the masked body.
	raw, err := json.Marshal(event.Body)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("Session event requires a body")
	}
	body := mask.MaskAny(fields).(map[string]any)
	for {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		if len(raw)+jsonbExpansion(body) <= maxEventBytes {
			return raw, nil
		}
		if event.Kind != "tool_result" && event.Kind != "setup" {
			return nil, errors.New("Session event too large")
		}
		output, ok := body["output"].(string)
		if ok && len(output) == 0 {
			// Even the metadata is too large. Emit a marker in place of
			// the result so the rest of the batch can still be delivered.
			return json.RawMessage(`{"output":"","truncated":true}`), nil
		}
		// A non-string output has no safe prefix. Keep the other fields.
		if event.Kind == "setup" {
			// A command's errors come last.
			body["output"] = lastUTF8(output, len(output)/2)
		} else {
			body["output"] = truncateUTF8(output, len(output)/2)
		}
		body["truncated"] = true
	}
}

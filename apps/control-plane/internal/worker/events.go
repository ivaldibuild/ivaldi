package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ivaldibuild/ivaldi/pkg/redact"
)

// Mask before truncation so a cut cannot expose a credential prefix. Allow
// space for jsonb whitespace added by PostgreSQL.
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
		if len(raw) <= 63*1024 {
			return raw, nil
		}
		output, ok := body["output"].(string)
		if event.Kind != "tool_result" || !ok || len(output) == 0 {
			return nil, errors.New("Session event too large")
		}
		body["output"] = strings.ToValidUTF8(output[:len(output)/2], "")
		body["truncated"] = true
	}
}

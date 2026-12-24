package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"iter"
	"maps"
	"slices"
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

// minCut is the shortest text that is cut to make a body fit, so a tool's name
// or a command's ID survives.
const minCut = 256

// longest returns the longest string in value, and a function to replace it.
func longest(value any, replace func(string)) (string, func(string)) {
	switch v := value.(type) {
	case string:
		return v, replace
	case map[string]any:
		return longestOf(maps.All(v), func(key string, s string) { v[key] = s })
	case []any:
		return longestOf(slices.All(v), func(i int, s string) { v[i] = s })
	}
	return "", replace
}

func longestOf[K any](children iter.Seq2[K, any], set func(K, string)) (string, func(string)) {
	var most string
	var replace func(string)
	for key, child := range children {
		text, change := longest(child, func(s string) { set(key, s) })
		if len(text) > len(most) {
			most, replace = text, change
		}
	}
	return most, replace
}

// dropNUL removes what PostgreSQL cannot store in JSON.
func dropNUL(value any) any {
	switch v := value.(type) {
	case string:
		return strings.ReplaceAll(v, "\x00", "")
	case map[string]any:
		clean := make(map[string]any, len(v))
		for key, child := range v {
			clean[strings.ReplaceAll(key, "\x00", "")] = dropNUL(child)
		}
		return clean
	case []any:
		for i := range v {
			v[i] = dropNUL(v[i])
		}
	}
	return value
}

// eventBody masks a body before cutting it to size, so a cut cannot expose a
// credential's prefix.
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
	body := mask.MaskAny(dropNUL(fields)).(map[string]any)
	for {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		if len(raw)+jsonbExpansion(body) <= maxEventBytes {
			return raw, nil
		}
		text, replace := longest(body, nil)
		_, isText := body["output"].(string)
		switch {
		case len(text) >= minCut && event.Kind == "setup":
			// A command's errors come last.
			replace(lastUTF8(text, len(text)/2))
		case len(text) >= minCut:
			replace(truncateUTF8(text, len(text)/2))
		case body["output"] != nil && !isText:
			// A non-string output has no safe prefix. Keep the other fields.
			body["output"] = ""
		default:
			// Even the metadata is too large. Emit a marker so the rest of
			// the batch can still be delivered.
			return json.RawMessage(`{"truncated":true}`), nil
		}
		body["truncated"] = true
	}
}

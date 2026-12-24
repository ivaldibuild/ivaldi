package worker

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
	"github.com/ivaldibuild/ivaldi/pkg/redact"
)

func TestToolResultStorageLimit(t *testing.T) {
	db := databasetest.New(t)
	tests := map[string]map[string]any{
		"array separators":   {"output": strings.Repeat("x", 60000), "values": make([]int, 2000)},
		"structured output":  {"output": make([]int, 30000), "tool": "build"},
		"oversized metadata": {"output": "ok", "metadata": make([]int, 30000)},
		"decimal expansion":  {"output": strings.Repeat("x", 60000), "number": json.Number("1e6000")},
	}
	for name, fields := range tests {
		t.Run(name, func(t *testing.T) {
			body, err := eventBody(redact.NewMasker(), Event{Kind: "tool_result", Body: fields})
			require.NoError(t, err)
			require.Contains(t, string(body), `"truncated":true`)
			if name == "structured output" {
				require.Contains(t, string(body), `"tool":"build"`)
			}
			var size int
			require.NoError(t, db.Raw("SELECT octet_length(?::jsonb::text)", string(body)).Scan(&size).Error)
			require.LessOrEqual(t, size, maxEventBytes)
		})
	}
}

func TestEventBodyCutsTheLongestText(t *testing.T) {
	body, err := eventBody(redact.NewMasker(), Event{Kind: "tool_call", Body: map[string]any{
		"tool": "write", "input": map[string]any{"path": "a.go", "content": strings.Repeat("x\x00", 70000)}}})
	require.NoError(t, err)
	require.LessOrEqual(t, len(body), maxEventBytes)
	require.NotContains(t, string(body), `\u0000`, "PostgreSQL refuses it")
	require.Contains(t, string(body), `"path":"a.go"`)
	require.Contains(t, string(body), `"tool":"write"`)
	require.Contains(t, string(body), `"truncated":true`)
	require.Contains(t, string(body), `"content":"xxx`)
}

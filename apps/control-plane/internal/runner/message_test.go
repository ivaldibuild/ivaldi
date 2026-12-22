package runner

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMessageLimits(t *testing.T) {
	in := MessageInput{Type: "test", ContractVersion: 1, ExpiresAt: time.Now().Add(time.Hour)}
	in.Body = json.RawMessage(`"` + strings.Repeat("x", MaxBodyBytes-2) + `"`)
	_, err := NewMessage(in)
	require.NoError(t, err)
	in.Body = append(in.Body, ' ')
	_, err = NewMessage(in)
	require.ErrorContains(t, err, "exceeds")
	in.Body = json.RawMessage(`{}`)
	in.ExpiresAt = time.Now().Add(-time.Second)
	_, err = NewMessage(in)
	require.ErrorContains(t, err, "expiry")
}

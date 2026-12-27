//go:build local

package worker

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/local"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

// Sandboxes that no worker holds stand in for those of a worker that died.
func TestReapingDeletesAContainerLeftBehind(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	key, err := ssh.NewPublicKey(public)
	require.NoError(t, err)

	provider := local.Provider{}
	create := func(name string) sandbox.Instance {
		session := fmt.Sprintf("%s-%d", name, time.Now().UnixNano())
		endpoint, err := provider.Create(ctx, sandbox.Spec{SessionID: session}, key)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, provider.Delete(context.Background(), endpoint.ID)) })
		return endpoint.Instance
	}
	ended, running := create("ended"), create("running")

	reaper := &reaper{
		sandboxes:        provider,
		statuses:         &fakeStatuses{status: map[string]string{ended.SessionID: "failed", running.SessionID: "running"}},
		activeSessionIDs: func() []string { return nil },
		logger:           logging.Nop(),
	}
	remaining, err := reaper.reap(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, remaining, "the running Session's")
	left, err := provider.List(ctx)
	require.NoError(t, err)
	assert.NotContains(t, left, ended)
	assert.Contains(t, left, running)
}

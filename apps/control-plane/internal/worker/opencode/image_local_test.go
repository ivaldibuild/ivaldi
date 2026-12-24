//go:build local

package opencode

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/local"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// The published image has the OpenCode that the adapter accepts, for the user
// the worker signs in as, and works over SSH with the model behind the tunnel.
func TestSandboxImage(t *testing.T) {
	if os.Getenv(local.ImageVariable) == "" {
		t.Skip(local.ImageVariable + " is not set")
	}
	model := newFakeModel(t)
	config := sandbox.Config{Provider: local.Provider{}, ReconnectTimeout: 10 * time.Second}
	machine, err := config.Open(t.Context(), sandbox.Spec{SessionID: "ses_image"}, model.Config.Handler)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, machine.Close()) })

	running, err := New().Start(t.Context(), worker.Input{
		Sandbox: machine,
		WorkDir: "/home/sandbox",
		Session: w.ClaimedSession{ID: "ses_01JGXQ3V5N8Z7K2M4P6R8T0W1Y", Model: "acme/m1"},
		Prompt:  "run once",
		Logger:  logging.Nop(),
		Mask:    func(...string) {},
	})
	require.NoError(t, err)
	events, result, err := wait(t, running)
	require.NoError(t, err)
	require.Equal(t, "Done after 1.", result.Summary)
	require.Equal(t, []string{"tool_call", "tool_result", "usage", "message", "usage"}, kinds(events))
}

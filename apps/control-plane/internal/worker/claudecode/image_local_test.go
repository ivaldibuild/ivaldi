//go:build local

package claudecode

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/local"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func TestSandboxImage(t *testing.T) {
	image := os.Getenv("IVALDI_TEST_CLAUDE_IMAGE")
	if image == "" {
		t.Skip("set IVALDI_TEST_CLAUDE_IMAGE to the built sandbox image")
	}
	for _, tc := range []struct {
		name, model  string
		subscription bool
	}{
		{"anthropic", anthropicModel, false}, {"bedrock", bedrockModel, false}, {"subscription", anthropicModel, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := sandbox.Config{Provider: local.Provider{}}
			machine, err := cfg.Open(t.Context(), sandbox.Spec{SessionID: "ses_claude", Profile: w.WorkerProfile{Base: image}}, fakeModel(t, tc.model, tc.subscription))
			require.NoError(t, err)
			defer func() { require.NoError(t, machine.Close()) }()
			exercise(t, machine, "/home/sandbox", tc.model, 0, tc.subscription)
		})
	}
}

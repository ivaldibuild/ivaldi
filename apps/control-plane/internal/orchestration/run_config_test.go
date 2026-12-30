package orchestration

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClaudeCodeRunConfig(t *testing.T) {
	cfg := RunConfig{Harness: "claude-code", ModelCredential: "team", MaxTurns: 8}
	for _, model := range []string{"", "anthropic/claude-sonnet-4-6", "bedrock/us.anthropic.claude-test:0"} {
		cfg.Model = model
		require.NoError(t, cfg.validate())
	}
	for _, model := range []string{"openai/gpt", "anthropic/", "anthropic/--help", "bedrock/a/b", "bedrock/a?query", "claude"} {
		cfg.Model = model
		require.Error(t, cfg.validate(), model)
	}
	cfg.Model = "anthropic/claude-sonnet-4-6"
	cfg.MaxCost = 1
	require.ErrorContains(t, cfg.validate(), "max_cost")
	cfg.Harness = "opencode"
	require.NoError(t, cfg.validate())
}

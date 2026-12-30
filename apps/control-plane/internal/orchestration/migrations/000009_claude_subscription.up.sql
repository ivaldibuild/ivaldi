ALTER TABLE orchestration.agent_configs
  ADD COLUMN claude_subscription BOOLEAN NOT NULL DEFAULT FALSE,
  ADD CONSTRAINT agent_configs_subscription_check CHECK (NOT claude_subscription OR harness = 'claude-code');

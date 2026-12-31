ALTER TABLE orchestration.agent_configs
  DROP CONSTRAINT agent_configs_harness_check,
  ADD CONSTRAINT agent_configs_harness_check CHECK (harness IN ('opencode', 'claude-code'));

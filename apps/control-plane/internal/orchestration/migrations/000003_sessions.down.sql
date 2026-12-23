DROP TABLE orchestration.session_events;
DROP TABLE orchestration.sessions;
DROP TABLE orchestration.sandbox_profiles;
ALTER TABLE orchestration.agent_configs
  DROP COLUMN harness, DROP COLUMN model, DROP COLUMN model_credential,
  DROP COLUMN tools, DROP COLUMN max_turns, DROP COLUMN max_cost;

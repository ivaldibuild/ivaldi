CREATE TABLE IF NOT EXISTS delivery.deployment_log_lines (
  position BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  deployment_id VARCHAR(30) NOT NULL,
  attempt VARCHAR(64) NOT NULL,
  sequence INTEGER NOT NULL,
  level VARCHAR(10) NOT NULL,
  message TEXT NOT NULL,
  attributes JSONB NULL,
  logged_at TIMESTAMPTZ NOT NULL,
  recorded_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  FOREIGN KEY (organization_id, deployment_id) REFERENCES delivery.deployments (organization_id, id)
);

COMMENT ON TABLE delivery.deployment_log_lines IS 'Append-only log the runtime agent keeps while it applies a deployment, secret values masked';
COMMENT ON COLUMN delivery.deployment_log_lines.position IS 'Orders every line; a reader passes the last position it saw to read what follows';
COMMENT ON COLUMN delivery.deployment_log_lines.organization_id IS 'ID of the organization the deployment belongs to';
COMMENT ON COLUMN delivery.deployment_log_lines.deployment_id IS 'ID of the deployment the line is about';
COMMENT ON COLUMN delivery.deployment_log_lines.attempt IS 'Runtime-agent-chosen ID of one run of the apply by one process';
COMMENT ON COLUMN delivery.deployment_log_lines.sequence IS 'Number of the line in its attempt, from zero; unique per attempt so a batch sent again is stored once';
COMMENT ON COLUMN delivery.deployment_log_lines.level IS 'Severity: debug, info, warn, or error';
COMMENT ON COLUMN delivery.deployment_log_lines.message IS 'The logged message';
COMMENT ON COLUMN delivery.deployment_log_lines.attributes IS 'Structured fields of the line, as a JSON object';
COMMENT ON COLUMN delivery.deployment_log_lines.logged_at IS 'Timestamp when the line was logged, by the runtime agent''s clock';
COMMENT ON COLUMN delivery.deployment_log_lines.recorded_at IS 'Timestamp when the line was stored';

CREATE UNIQUE INDEX IF NOT EXISTS idx_deployment_log_lines_attempt ON delivery.deployment_log_lines(deployment_id, attempt, sequence);
CREATE INDEX IF NOT EXISTS idx_deployment_log_lines_deployment ON delivery.deployment_log_lines(organization_id, deployment_id, position);

-- Keep the counter even when every message has been acknowledged.
CREATE TABLE runner.inboxes (
  organization_id VARCHAR(30) NOT NULL,
  principal_id VARCHAR(30) NOT NULL,
  last_sequence BIGINT NOT NULL DEFAULT 0 CHECK (last_sequence >= 0),
  worker_version VARCHAR(255) NOT NULL,
  contracts JSONB NOT NULL DEFAULT '{}',
  heartbeat_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (organization_id, principal_id)
);

CREATE TABLE runner.runner_messages (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  principal_id VARCHAR(30) NOT NULL,
  sequence BIGINT NOT NULL CHECK (sequence > 0),
  type TEXT NOT NULL CHECK (btrim(type) <> ''),
  contract_version INTEGER NOT NULL CHECK (contract_version > 0),
  body JSONB NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  FOREIGN KEY (organization_id, principal_id) REFERENCES runner.inboxes (organization_id, principal_id),
  UNIQUE (organization_id, principal_id, sequence)
);

CREATE INDEX ix_runner_messages_expiry ON runner.runner_messages (expires_at);

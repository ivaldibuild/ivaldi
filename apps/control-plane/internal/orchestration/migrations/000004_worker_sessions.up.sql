ALTER TABLE orchestration.sessions
  ADD COLUMN worker_principal_id VARCHAR(30) NOT NULL DEFAULT '',
  ADD COLUMN lease_expires_at TIMESTAMPTZ,
  ADD COLUMN last_worker_sequence BIGINT NOT NULL DEFAULT 0 CHECK (last_worker_sequence >= 0),
  ADD COLUMN summary TEXT NOT NULL DEFAULT '',
  ADD CHECK (lease_expires_at IS NULL OR
    (worker_principal_id <> '' AND status IN ('provisioning','running','waiting')));

CREATE INDEX ix_session_expiry ON orchestration.sessions (lease_expires_at, id)
  WHERE lease_expires_at IS NOT NULL;
CREATE INDEX ix_session_worker ON orchestration.sessions (organization_id, worker_principal_id)
  WHERE lease_expires_at IS NOT NULL;

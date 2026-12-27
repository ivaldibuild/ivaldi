CREATE TABLE credentials.worker_grants (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  worker_pool_id VARCHAR(30) NOT NULL,
  worker_id VARCHAR(30) NOT NULL,
  secret_store_id VARCHAR(30) NOT NULL REFERENCES credentials.secret_stores(id),
  mode VARCHAR(30) NOT NULL,
  token_id VARCHAR(255) NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON TABLE credentials.worker_grants IS 'Access the control plane granted a worker to a secret store that holds its pool''s keys; never the credential granted';
COMMENT ON COLUMN credentials.worker_grants.id IS 'Primary key of the grant (wkg_ prefixed ULID)';
COMMENT ON COLUMN credentials.worker_grants.worker_pool_id IS 'ID of the worker''s pool; no cross-capability foreign key';
COMMENT ON COLUMN credentials.worker_grants.worker_id IS 'ID of the worker''s principal; no cross-capability foreign key';
COMMENT ON COLUMN credentials.worker_grants.token_id IS 'What was granted, such as a federated JWT''s ID; never the credential';
COMMENT ON COLUMN credentials.worker_grants.expires_at IS 'Timestamp when what was granted expires';

CREATE INDEX idx_worker_grants_pool ON credentials.worker_grants(organization_id, worker_pool_id, created_at);

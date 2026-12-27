CREATE TABLE runner.worker_pool_keys (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  worker_pool_id VARCHAR(30) NOT NULL REFERENCES runner.worker_pools (id),
  purpose VARCHAR(30) NOT NULL CHECK (purpose IN ('sandbox_provider', 'model')),
  name VARCHAR(255) NOT NULL,
  secret_store_id VARCHAR(30) NOT NULL,
  path VARCHAR(512) NOT NULL CHECK (btrim(path) <> ''),
  field VARCHAR(255) NOT NULL DEFAULT '',
  version VARCHAR(255) NOT NULL DEFAULT '',
  base_url VARCHAR(2048) NOT NULL DEFAULT '',
  header VARCHAR(255) NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  -- The sandbox provider's key has no name, so a pool has at most one.
  CHECK ((purpose = 'sandbox_provider') = (name = '')),
  CONSTRAINT uq_worker_pool_keys_name UNIQUE (worker_pool_id, purpose, name)
);

COMMENT ON TABLE runner.worker_pool_keys IS 'Where the keys a pool''s workers use are kept; never the keys';
COMMENT ON COLUMN runner.worker_pool_keys.id IS 'Worker Pool key ID (wpk)';
COMMENT ON COLUMN runner.worker_pool_keys.name IS 'The model credential''s name, which Agents use; empty for the sandbox provider''s key';
COMMENT ON COLUMN runner.worker_pool_keys.secret_store_id IS 'Secret Store that holds the key; no cross-capability foreign key';
COMMENT ON COLUMN runner.worker_pool_keys.base_url IS 'Where workers send a model credential''s key';

CREATE INDEX ix_worker_pool_keys_secret_store ON runner.worker_pool_keys (organization_id, secret_store_id);

-- What a worker last reported about its keys. NULL means it is older and reads
-- only key files.
ALTER TABLE runner.inboxes ADD COLUMN pool_keys JSONB;

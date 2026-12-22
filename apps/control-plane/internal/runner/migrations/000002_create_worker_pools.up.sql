CREATE TABLE runner.worker_pools (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  slug VARCHAR(63) NOT NULL CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
  display_name VARCHAR(255) NOT NULL CHECK (btrim(display_name) <> ''),
  sandbox_provider VARCHAR(63) NOT NULL CHECK (sandbox_provider ~ '^[a-z0-9]+([.-][a-z0-9]+)*$'),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  archived_at TIMESTAMPTZ NULL
);

COMMENT ON TABLE runner.worker_pools IS 'Organization-owned pools of workers that run Sessions';
COMMENT ON COLUMN runner.worker_pools.id IS 'Worker Pool ID (wpl), also the pool on IAM worker enrolments and workloads';

CREATE UNIQUE INDEX uq_worker_pools_active_slug ON runner.worker_pools (organization_id, slug)
  WHERE archived_at IS NULL;

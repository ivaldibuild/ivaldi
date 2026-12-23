ALTER TABLE orchestration.agent_configs
  ADD COLUMN harness TEXT NOT NULL DEFAULT 'opencode' CHECK (harness = 'opencode'),
  ADD COLUMN model TEXT NOT NULL DEFAULT '',
  ADD COLUMN model_credential TEXT NOT NULL DEFAULT '',
  ADD COLUMN tools JSONB NOT NULL DEFAULT '[]',
  ADD COLUMN max_turns INTEGER NOT NULL DEFAULT 0 CHECK (max_turns >= 0),
  ADD COLUMN max_cost DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (max_cost >= 0);

CREATE TABLE orchestration.sandbox_profiles (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  project_id VARCHAR(30) NOT NULL,
  name TEXT NOT NULL,
  base TEXT NOT NULL,
  resources JSONB NOT NULL,
  setup JSONB NOT NULL,
  egress JSONB NOT NULL,
  max_duration TEXT NOT NULL CHECK (max_duration::interval > interval '0' AND max_duration::interval <= interval '24 hours'),
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  archived_at TIMESTAMPTZ,
  UNIQUE (organization_id, project_id, id)
);
CREATE INDEX ix_profiles_project ON orchestration.sandbox_profiles (organization_id, project_id, created_at, id);

CREATE TABLE orchestration.sessions (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  workspace_id VARCHAR(30) NOT NULL,
  project_id VARCHAR(30) NOT NULL,
  work_item_id VARCHAR(30) NOT NULL,
  agent_id VARCHAR(30) NOT NULL,
  principal_id VARCHAR(30) NOT NULL UNIQUE,
  delegator_principal_id VARCHAR(30) NOT NULL,
  trigger TEXT NOT NULL CHECK (trigger = 'person'),
  sources JSONB NOT NULL,
  base_ref TEXT NOT NULL,
  branch TEXT NOT NULL,
  instructions TEXT NOT NULL CHECK (octet_length(instructions) <= 16384),
  mode TEXT NOT NULL CHECK (mode IN ('plan_first','direct')),
  sandbox_profile_id VARCHAR(30) NOT NULL,
  worker_pool_id VARCHAR(30) NOT NULL,
  agent_config JSONB NOT NULL,
  sandbox_profile JSONB NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('queued','provisioning','running','waiting','succeeded','failed','cancelled')),
  status_reason TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL,
  started_at TIMESTAMPTZ,
  ended_at TIMESTAMPTZ,
  UNIQUE (organization_id, id),
  FOREIGN KEY (organization_id, project_id, sandbox_profile_id)
    REFERENCES orchestration.sandbox_profiles (organization_id, project_id, id)
);
CREATE INDEX ix_sessions_project ON orchestration.sessions (organization_id, project_id, created_at, id);
CREATE INDEX ix_sessions_item ON orchestration.sessions (organization_id, work_item_id, created_at, id);
CREATE INDEX ix_sessions_queue ON orchestration.sessions (organization_id, worker_pool_id, created_at, id) WHERE status = 'queued';

CREATE TABLE orchestration.session_events (
  organization_id VARCHAR(30) NOT NULL,
  session_id VARCHAR(30) NOT NULL,
  sequence BIGINT NOT NULL CHECK (sequence > 0),
  kind TEXT NOT NULL,
  occurred_at TIMESTAMPTZ NOT NULL,
  body JSONB NOT NULL CHECK (octet_length(body::text) <= 65536),
  PRIMARY KEY (session_id, sequence),
  FOREIGN KEY (organization_id, session_id) REFERENCES orchestration.sessions (organization_id, id)
);

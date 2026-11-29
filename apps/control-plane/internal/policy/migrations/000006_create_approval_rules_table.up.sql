CREATE TABLE IF NOT EXISTS policy.approval_rules (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  workspace_id VARCHAR(30) NULL,
  action VARCHAR(100) NOT NULL,
  environment_tiers TEXT[] NOT NULL DEFAULT '{}',
  environment_ids TEXT[] NOT NULL DEFAULT '{}',
  reason VARCHAR(500) NOT NULL DEFAULT '',
  created_by_principal_id VARCHAR(30) NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  archived_at TIMESTAMPTZ NULL,
  archived_by_principal_id VARCHAR(30) NULL,
  CONSTRAINT chk_approval_rules_action CHECK (action IN ('deployment.create')),
  CONSTRAINT chk_approval_rules_tiers CHECK (environment_tiers <@ ARRAY['development', 'staging', 'production', 'other']::TEXT[]),
  -- A rule that matches nothing would never apply.
  CONSTRAINT chk_approval_rules_matches CHECK (cardinality(environment_tiers) > 0 OR cardinality(environment_ids) > 0),
  CONSTRAINT chk_approval_rules_environments CHECK (cardinality(environment_ids) <= 100),
  CONSTRAINT chk_approval_rules_archived CHECK ((archived_at IS NULL) = (archived_by_principal_id IS NULL))
);

COMMENT ON TABLE policy.approval_rules IS 'Approval rules: an organization''s or a workspace''s rule that an action on matching environments waits for a person''s approval (ADR 0019). Archived rules stay, since approval requests and decisions name them';
COMMENT ON COLUMN policy.approval_rules.id IS 'Primary key of the rule (arl_ prefixed ULID); decisions name it as their rule';
COMMENT ON COLUMN policy.approval_rules.organization_id IS 'ID of the organization the rule belongs to; on its own, the rule applies to every workspace; no cross-capability foreign key';
COMMENT ON COLUMN policy.approval_rules.workspace_id IS 'ID of the workspace the rule applies to; NULL for an organization rule; no cross-capability foreign key';
COMMENT ON COLUMN policy.approval_rules.action IS 'What the rule gates; so far only deployment.create';
COMMENT ON COLUMN policy.approval_rules.environment_tiers IS 'Environment tiers the rule matches, sorted and without duplicates';
COMMENT ON COLUMN policy.approval_rules.environment_ids IS 'IDs of the environments the rule matches, sorted and without duplicates; no cross-capability foreign key';
COMMENT ON COLUMN policy.approval_rules.reason IS 'What approvers and requesters are shown; empty to say which tier or environment matched';
COMMENT ON COLUMN policy.approval_rules.created_by_principal_id IS 'ID of the principal that created the rule; no cross-capability foreign key';
COMMENT ON COLUMN policy.approval_rules.created_at IS 'Timestamp when the rule was created';
COMMENT ON COLUMN policy.approval_rules.updated_at IS 'Timestamp when the rule last changed';
COMMENT ON COLUMN policy.approval_rules.archived_at IS 'Timestamp when the rule was archived and stopped matching; NULL while it is active';
COMMENT ON COLUMN policy.approval_rules.archived_by_principal_id IS 'ID of the principal that archived the rule; no cross-capability foreign key';

CREATE UNIQUE INDEX IF NOT EXISTS idx_approval_rules_organization ON policy.approval_rules(organization_id, id);
-- The authorizer reads an organization's active rules for one action on every request it gates.
CREATE INDEX IF NOT EXISTS idx_approval_rules_active ON policy.approval_rules(organization_id, action) WHERE archived_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_approval_rules_listing ON policy.approval_rules(organization_id, workspace_id, created_at, id);

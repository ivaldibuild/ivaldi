ALTER TABLE policy.approval_rules ADD COLUMN IF NOT EXISTS exempt_rollbacks BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN policy.approval_rules.exempt_rollbacks IS 'Whether a rollback to the release that ran on the target just before the current one, replaying what it ran there, starts without approval';

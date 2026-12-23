-- Older authorizers cannot enforce the Agent restriction. Even expired or
-- revoked rows would prevent reapplying the NOT NULL binding on upgrade.
DO $$
BEGIN
  LOCK TABLE iam.agent_sessions IN ACCESS EXCLUSIVE MODE;
  IF EXISTS (SELECT 1 FROM iam.agent_sessions) THEN
    RAISE EXCEPTION 'cannot roll back IAM migration 34 while Session identities exist';
  END IF;
  ALTER TABLE iam.agent_sessions DROP COLUMN agent_principal_id;
END $$;
ALTER TABLE iam.agents DROP CONSTRAINT uq_agents_organization_principal;
COMMENT ON TABLE iam.agent_session_scopes IS 'Resources an agent session is limited to; effective access is the delegator''s access intersected with these';

ALTER TABLE iam.agent_sessions DROP COLUMN agent_principal_id;
ALTER TABLE iam.agents DROP CONSTRAINT uq_agents_organization_principal;
COMMENT ON TABLE iam.agent_session_scopes IS 'Resources an agent session is limited to; effective access is the delegator''s access intersected with these';

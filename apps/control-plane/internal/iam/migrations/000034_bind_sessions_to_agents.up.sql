-- This is the first release that creates Session identities. Use the
-- Agent subtype as the target so another kind of principal cannot act as one.
ALTER TABLE iam.agents ADD CONSTRAINT uq_agents_organization_principal
  UNIQUE (organization_id, principal_id);

ALTER TABLE iam.agent_sessions
  ADD COLUMN agent_principal_id VARCHAR(30) NOT NULL,
  ADD CONSTRAINT fk_agent_sessions_agent FOREIGN KEY (organization_id, agent_principal_id)
    REFERENCES iam.agents (organization_id, principal_id);

COMMENT ON COLUMN iam.agent_sessions.agent_principal_id IS 'Agent whose access bounds this Session together with the delegator and scope';
COMMENT ON TABLE iam.agent_session_scopes IS 'Resources within which an Agent and the Session delegator must both have access';

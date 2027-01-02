CREATE TABLE IF NOT EXISTS iam.linked_accounts (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  principal_id VARCHAR(30) NOT NULL REFERENCES iam.users (principal_id),
  provider VARCHAR(50) NOT NULL,
  host VARCHAR(255) NOT NULL,
  external_user_id VARCHAR(255) NOT NULL,
  username VARCHAR(255) NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  FOREIGN KEY (organization_id, principal_id) REFERENCES iam.principals (organization_id, id)
);

COMMENT ON TABLE iam.linked_accounts IS 'Links a user to their account at a provider such as GitHub, to recognize them there; it never signs anyone in';
COMMENT ON COLUMN iam.linked_accounts.id IS 'Primary key of the linked account (lac_ prefixed ULID)';
COMMENT ON COLUMN iam.linked_accounts.organization_id IS 'ID of the organization the user belongs to';
COMMENT ON COLUMN iam.linked_accounts.principal_id IS 'ID of the user principal who proved they hold the account';
COMMENT ON COLUMN iam.linked_accounts.provider IS 'Provider of the account, e.g., github';
COMMENT ON COLUMN iam.linked_accounts.host IS 'Host of the provider, e.g., github.com, lowercase';
COMMENT ON COLUMN iam.linked_accounts.external_user_id IS 'The provider''s stable ID for the account, e.g., the GitHub numeric user ID';
COMMENT ON COLUMN iam.linked_accounts.username IS 'Username when the account was linked, for display only';
COMMENT ON COLUMN iam.linked_accounts.created_at IS 'Timestamp when the account was linked';

CREATE UNIQUE INDEX IF NOT EXISTS idx_linked_accounts_external_user ON iam.linked_accounts(organization_id, provider, host, external_user_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_linked_accounts_principal ON iam.linked_accounts(organization_id, principal_id, provider, host);

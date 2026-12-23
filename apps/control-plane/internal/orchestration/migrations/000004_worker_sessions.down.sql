ALTER TABLE orchestration.sessions
  DROP COLUMN summary,
  DROP COLUMN last_worker_sequence,
  DROP COLUMN lease_expires_at,
  DROP COLUMN worker_principal_id;

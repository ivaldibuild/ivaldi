DROP TABLE orchestration.comment_replies;
DROP TABLE orchestration.comment_requests;
ALTER TABLE orchestration.session_pull_requests DROP COLUMN current_session_id;
UPDATE orchestration.sessions SET trigger = 'person';
ALTER TABLE orchestration.sessions
  DROP COLUMN background,
  DROP COLUMN continues,
  DROP COLUMN trigger_url,
  DROP CONSTRAINT sessions_trigger_check,
  ADD CONSTRAINT sessions_trigger_check CHECK (trigger = 'person');
COMMENT ON COLUMN orchestration.session_pull_requests.session_id IS NULL;

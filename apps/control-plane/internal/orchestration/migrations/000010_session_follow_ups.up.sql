-- Sessions that a comment started, which work further on an open pull request.
ALTER TABLE orchestration.sessions
  DROP CONSTRAINT sessions_trigger_check,
  ADD CONSTRAINT sessions_trigger_check CHECK (trigger IN ('person', 'comment')),
  ADD COLUMN trigger_url TEXT NOT NULL DEFAULT '',
  ADD COLUMN continues JSONB NOT NULL DEFAULT '[]',
  ADD COLUMN background TEXT NOT NULL DEFAULT '' CHECK (octet_length(background) <= 32768);
COMMENT ON COLUMN orchestration.sessions.continues IS 'Open pull requests whose branches the Session works on, at most one for each Source';
COMMENT ON COLUMN orchestration.sessions.background IS 'What other people wrote around the comment; context for the model, never instructions';

-- A follow-up works on another Session's pull request.
ALTER TABLE orchestration.session_pull_requests ADD COLUMN current_session_id VARCHAR(30);
UPDATE orchestration.session_pull_requests SET current_session_id = session_id;
ALTER TABLE orchestration.session_pull_requests
  ALTER COLUMN current_session_id SET NOT NULL,
  ADD FOREIGN KEY (organization_id, current_session_id) REFERENCES orchestration.sessions (organization_id, id);
COMMENT ON COLUMN orchestration.session_pull_requests.session_id IS 'The Session that opened it';
COMMENT ON COLUMN orchestration.session_pull_requests.current_session_id IS 'The last Session that worked on it';

-- The comments addressed to Ivaldi that it has dealt with, so that a webhook
-- delivered twice starts nothing twice.
CREATE TABLE orchestration.comment_requests (
  organization_id VARCHAR(30) NOT NULL,
  source_id VARCHAR(30) NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('conversation', 'review', 'line')),
  external_id TEXT NOT NULL,
  number INTEGER NOT NULL CHECK (number > 0),
  thread TEXT NOT NULL DEFAULT '',
  url TEXT NOT NULL,
  author_id TEXT NOT NULL,
  author_login TEXT NOT NULL,
  principal_id VARCHAR(30),
  outcome TEXT NOT NULL CHECK (outcome IN ('started', 'passed_on', 'refused', 'not_connected')),
  session_id VARCHAR(30),
  created_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (organization_id, source_id, kind, external_id),
  FOREIGN KEY (organization_id, session_id) REFERENCES orchestration.sessions (organization_id, id),
  CHECK ((outcome IN ('started', 'passed_on')) = (session_id IS NOT NULL))
);
COMMENT ON COLUMN orchestration.comment_requests.source_id IS 'Source whose repository it is in; no cross-capability foreign key';
COMMENT ON COLUMN orchestration.comment_requests.external_id IS 'The provider''s ID, which is unique only within a kind';
COMMENT ON COLUMN orchestration.comment_requests.author_id IS 'The provider''s stable ID of the account that wrote it';
COMMENT ON COLUMN orchestration.comment_requests.principal_id IS 'The user the account belongs to; null when it is not connected';
CREATE INDEX ix_comment_requests_session ON orchestration.comment_requests (organization_id, session_id, created_at) WHERE session_id IS NOT NULL;
CREATE INDEX ix_comment_requests_author ON orchestration.comment_requests (organization_id, author_id) WHERE outcome = 'not_connected';

-- What Ivaldi says back. A reply is written with the change it reports, and
-- sent afterwards.
CREATE TABLE orchestration.comment_replies (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  source_id VARCHAR(30) NOT NULL,
  number INTEGER NOT NULL CHECK (number > 0),
  thread TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending', 'sent', 'failed')),
  attempts INTEGER NOT NULL DEFAULT 0,
  next_attempt_at TIMESTAMPTZ NOT NULL,
  error TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX ix_comment_replies_pending ON orchestration.comment_replies (next_attempt_at) WHERE status = 'pending';

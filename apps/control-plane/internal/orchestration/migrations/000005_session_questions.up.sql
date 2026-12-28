-- The last question a Session asked, and how long it had waited for answers
-- before that one.
ALTER TABLE orchestration.sessions
  ADD COLUMN question JSONB,
  ADD COLUMN waited_seconds BIGINT NOT NULL DEFAULT 0 CHECK (waited_seconds >= 0);

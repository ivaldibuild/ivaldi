-- The pull requests that Sessions opened, and what became of them.
CREATE TABLE orchestration.session_pull_requests (
  organization_id VARCHAR(30) NOT NULL,
  source_id VARCHAR(30) NOT NULL,
  number INTEGER NOT NULL CHECK (number > 0),
  session_id VARCHAR(30) NOT NULL,
  work_item_id VARCHAR(30) NOT NULL,
  url TEXT NOT NULL,
  branch TEXT NOT NULL,
  base TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('open','merged','closed')),
  merge_commit TEXT NOT NULL DEFAULT '',
  opened_at TIMESTAMPTZ NOT NULL,
  settled_at TIMESTAMPTZ,
  next_check_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (organization_id, source_id, number),
  FOREIGN KEY (organization_id, session_id) REFERENCES orchestration.sessions (organization_id, id),
  CHECK ((status = 'open') = (settled_at IS NULL))
);
COMMENT ON COLUMN orchestration.session_pull_requests.source_id IS 'Source it was opened in; no cross-capability foreign key';
COMMENT ON COLUMN orchestration.session_pull_requests.status IS 'closed means closed without being merged; it can be reopened, and merged is final';
COMMENT ON COLUMN orchestration.session_pull_requests.next_check_at IS 'When to ask the provider about an open one, in case its webhook was missed';

CREATE INDEX ix_pull_requests_item ON orchestration.session_pull_requests (organization_id, work_item_id, opened_at);
CREATE INDEX ix_pull_requests_check ON orchestration.session_pull_requests (next_check_at) WHERE status = 'open';

-- Those opened before this version, which are all checked at once.
INSERT INTO orchestration.session_pull_requests
  (organization_id, source_id, number, session_id, work_item_id, url, branch, base, status, opened_at, next_check_at)
SELECT DISTINCT ON (e.organization_id, e.body->>'source_id', e.body->>'number')
  e.organization_id, e.body->>'source_id', (e.body->>'number')::integer, s.id, s.work_item_id,
  e.body->>'url', s.branch, e.body->>'base', 'open', e.occurred_at, now()
FROM orchestration.session_events e
JOIN orchestration.sessions s ON s.organization_id = e.organization_id AND s.id = e.session_id
WHERE e.kind = 'pull_request'
ORDER BY e.organization_id, e.body->>'source_id', e.body->>'number', e.occurred_at;

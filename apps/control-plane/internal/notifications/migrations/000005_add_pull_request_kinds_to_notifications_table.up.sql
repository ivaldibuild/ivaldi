ALTER TABLE notifications.notifications
  DROP CONSTRAINT IF EXISTS chk_notifications_kind;
ALTER TABLE notifications.notifications
  ADD CONSTRAINT chk_notifications_kind CHECK (kind IN ('approval_requested', 'approval_decided', 'session_waiting', 'session_failed',
    'session_pull_request_merged', 'session_pull_request_closed'));

COMMENT ON COLUMN notifications.notifications.kind IS 'approval_requested asks someone to decide a request; approval_decided tells the requester''s side how it was decided; session_waiting tells the person who started a Session that it waits for them; session_failed tells them that it failed; session_pull_request_merged and session_pull_request_closed tell them what became of its pull request';

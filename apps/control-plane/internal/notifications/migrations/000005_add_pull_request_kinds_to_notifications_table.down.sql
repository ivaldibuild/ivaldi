-- The earlier version cannot hold or read these kinds.
DELETE FROM notifications.notifications WHERE kind IN ('session_pull_request_merged', 'session_pull_request_closed');
ALTER TABLE notifications.notifications
  DROP CONSTRAINT IF EXISTS chk_notifications_kind;
ALTER TABLE notifications.notifications
  ADD CONSTRAINT chk_notifications_kind CHECK (kind IN ('approval_requested', 'approval_decided', 'session_waiting', 'session_failed'));

COMMENT ON COLUMN notifications.notifications.kind IS 'approval_requested asks someone to decide a request; approval_decided tells the requester''s side how it was decided; session_waiting tells the person who started a Session that it waits for them; session_failed tells them that it failed';

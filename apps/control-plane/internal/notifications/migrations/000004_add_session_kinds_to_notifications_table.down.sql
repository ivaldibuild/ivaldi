-- The earlier version cannot hold or read these kinds.
DELETE FROM notifications.notifications WHERE kind IN ('session_waiting', 'session_failed');
ALTER TABLE notifications.notifications
  DROP CONSTRAINT IF EXISTS chk_notifications_kind;
ALTER TABLE notifications.notifications
  ADD CONSTRAINT chk_notifications_kind CHECK (kind IN ('approval_requested', 'approval_decided'));

COMMENT ON COLUMN notifications.notifications.kind IS 'approval_requested asks someone to decide a request; approval_decided tells the requester''s side how it was decided';

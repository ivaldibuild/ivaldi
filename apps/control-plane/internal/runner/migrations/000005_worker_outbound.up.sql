-- What a worker last reported about where its Sessions run. NULL means it did
-- not say: it is older, or has no sandbox provider.
ALTER TABLE runner.inboxes
  ADD COLUMN outbound VARCHAR(16) CHECK (outbound IN ('blocked', 'open')),
  ADD COLUMN model_credentials JSONB;

-- Older workers omit capacity. An explicit zero means the worker is busy.
ALTER TABLE runner.inboxes ADD COLUMN free_slots INTEGER CHECK (free_slots >= 0);

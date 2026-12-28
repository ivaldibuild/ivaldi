-- The models that the worker's keys can use, for each model credential, as its
-- provider listed them. NULL means that the worker has not said.
ALTER TABLE runner.inboxes ADD COLUMN models JSONB;

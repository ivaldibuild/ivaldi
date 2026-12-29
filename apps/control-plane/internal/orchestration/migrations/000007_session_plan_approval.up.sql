-- When a person approved the plan of a plan_first Session.
ALTER TABLE orchestration.sessions ADD COLUMN plan_approved_at TIMESTAMPTZ;

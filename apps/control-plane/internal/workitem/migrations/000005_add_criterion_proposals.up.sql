-- What an agent Session proposes as evidence that a criterion is met. A person
-- confirms it by marking the criterion met, so a met criterion has none.
ALTER TABLE work_item.work_item_acceptance_criteria
  ADD COLUMN IF NOT EXISTS proposal_kind VARCHAR(50) NULL,
  ADD COLUMN IF NOT EXISTS proposal_reference TEXT NULL CHECK (btrim(proposal_reference) <> ''),
  ADD COLUMN IF NOT EXISTS proposal_session_id VARCHAR(30) NULL,
  ADD COLUMN IF NOT EXISTS proposed_by_principal_id VARCHAR(30) NULL,
  ADD COLUMN IF NOT EXISTS proposed_at TIMESTAMPTZ NULL,
  ADD CONSTRAINT chk_work_item_criteria_proposal CHECK (
    num_nulls(proposal_kind, proposal_reference, proposal_session_id, proposed_by_principal_id, proposed_at) IN (0, 5)
    AND NOT (met AND proposed_at IS NOT NULL)
  );

COMMENT ON COLUMN work_item.work_item_acceptance_criteria.proposal_kind IS 'Kind of evidence an agent Session proposes';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.proposal_reference IS 'Check, commit SHA, pull request reference, or note text the proposal names';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.proposal_session_id IS 'Session that proposed the criterion is met; no cross-capability foreign key';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.proposed_by_principal_id IS 'agent_session principal that proposed it; no cross-capability foreign key';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.proposed_at IS 'When it was proposed';

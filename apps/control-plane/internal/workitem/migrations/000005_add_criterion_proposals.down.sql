ALTER TABLE work_item.work_item_acceptance_criteria
  DROP CONSTRAINT IF EXISTS chk_work_item_criteria_proposal,
  DROP COLUMN IF EXISTS proposal_kind,
  DROP COLUMN IF EXISTS proposal_reference,
  DROP COLUMN IF EXISTS proposal_session_id,
  DROP COLUMN IF EXISTS proposed_by_principal_id,
  DROP COLUMN IF EXISTS proposed_at;

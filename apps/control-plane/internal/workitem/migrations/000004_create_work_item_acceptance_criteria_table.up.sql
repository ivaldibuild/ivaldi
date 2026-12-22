CREATE TABLE IF NOT EXISTS work_item.work_item_acceptance_criteria (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  work_item_id VARCHAR(30) NOT NULL,
  position INTEGER NOT NULL CHECK (position >= 0),
  description TEXT NOT NULL CHECK (btrim(description) <> ''),
  met BOOLEAN NOT NULL DEFAULT false,
  evidence_kind VARCHAR(50) NULL CHECK (evidence_kind IN ('check', 'commit', 'pull_request', 'note')),
  evidence_reference TEXT NULL CHECK (btrim(evidence_reference) <> ''),
  met_by_principal_id VARCHAR(30) NULL CHECK (btrim(met_by_principal_id) <> ''),
  met_at TIMESTAMPTZ NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT chk_work_item_criteria_evidence CHECK (
    met = (evidence_kind IS NOT NULL) AND met = (evidence_reference IS NOT NULL)
    AND met = (met_by_principal_id IS NOT NULL) AND met = (met_at IS NOT NULL)
  ),
  -- Allow positions to swap in one transaction.
  CONSTRAINT uq_work_item_criteria_position UNIQUE (work_item_id, position) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (organization_id, work_item_id) REFERENCES work_item.work_items (organization_id, id)
);

COMMENT ON TABLE work_item.work_item_acceptance_criteria IS 'Ordered criteria a Work Item must satisfy and the evidence for each';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.id IS 'Acceptance criterion ID (wac_ prefixed ULID)';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.organization_id IS 'Organization the Work Item belongs to';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.work_item_id IS 'Work Item that owns this criterion';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.position IS 'Zero-based position within the Work Item';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.description IS 'What must be true to meet this criterion';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.met IS 'Whether the criterion is currently met';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.evidence_kind IS 'Kind of supporting evidence';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.evidence_reference IS 'Check ID, commit SHA, pull request reference, or note text';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.met_by_principal_id IS 'Principal that marked the criterion met';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.met_at IS 'When the criterion was marked met';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.created_at IS 'When the criterion was added';
COMMENT ON COLUMN work_item.work_item_acceptance_criteria.updated_at IS 'Last change to the description or evidence';

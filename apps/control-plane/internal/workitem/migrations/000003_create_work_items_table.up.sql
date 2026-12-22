CREATE TABLE IF NOT EXISTS work_item.work_items (
  id VARCHAR(30) PRIMARY KEY,
  organization_id VARCHAR(30) NOT NULL,
  workspace_id VARCHAR(30) NOT NULL,
  project_id VARCHAR(30) NOT NULL,
  number BIGINT NOT NULL CHECK (number > 0),
  title VARCHAR(512) NOT NULL CHECK (btrim(title) <> ''),
  description TEXT NOT NULL DEFAULT '',
  kind VARCHAR(50) NOT NULL CHECK (kind IN ('task', 'bug', 'feature', 'chore', 'incident')),
  priority VARCHAR(50) NOT NULL CHECK (priority IN ('none', 'low', 'medium', 'high', 'urgent')),
  labels TEXT[] NOT NULL DEFAULT '{}',
  status VARCHAR(50) NOT NULL CHECK (status IN ('open', 'ready', 'in_progress', 'in_review', 'blocked', 'done', 'cancelled')),
  started_at TIMESTAMPTZ NULL,
  completed_at TIMESTAMPTZ NULL,
  blocked_reason TEXT NULL CHECK (btrim(blocked_reason) <> ''),
  owner_team_id VARCHAR(30) NOT NULL,
  assignee_principal_id VARCHAR(30) NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  archived_at TIMESTAMPTZ NULL,
  CONSTRAINT uq_work_items_number UNIQUE (organization_id, project_id, number),
  CONSTRAINT chk_work_items_started CHECK (status NOT IN ('in_progress', 'in_review') OR started_at IS NOT NULL),
  CONSTRAINT chk_work_items_completed CHECK ((status IN ('done', 'cancelled')) = (completed_at IS NOT NULL)),
  CONSTRAINT chk_work_items_blocked CHECK ((status = 'blocked') = (blocked_reason IS NOT NULL))
);

COMMENT ON TABLE work_item.work_items IS 'Project work with a stable number and ordered acceptance criteria';
COMMENT ON COLUMN work_item.work_items.id IS 'Work Item ID (wki_ prefixed ULID)';
COMMENT ON COLUMN work_item.work_items.organization_id IS 'Organization the Work Item belongs to';
COMMENT ON COLUMN work_item.work_items.workspace_id IS 'Workspace containing the Project';
COMMENT ON COLUMN work_item.work_items.project_id IS 'Project the Work Item belongs to';
COMMENT ON COLUMN work_item.work_items.number IS 'Positive Project-local number retained on archive';
COMMENT ON COLUMN work_item.work_items.title IS 'Short summary of the work';
COMMENT ON COLUMN work_item.work_items.description IS 'Intent and context of the work';
COMMENT ON COLUMN work_item.work_items.kind IS 'Type of work';
COMMENT ON COLUMN work_item.work_items.priority IS 'Urgency of the work';
COMMENT ON COLUMN work_item.work_items.labels IS 'Sorted, distinct labels';
COMMENT ON COLUMN work_item.work_items.status IS 'Current workflow status';
COMMENT ON COLUMN work_item.work_items.started_at IS 'First entry into progress or review';
COMMENT ON COLUMN work_item.work_items.completed_at IS 'When the item became done or cancelled, cleared on reopening';
COMMENT ON COLUMN work_item.work_items.blocked_reason IS 'Reason work cannot proceed, only while blocked';
COMMENT ON COLUMN work_item.work_items.owner_team_id IS 'Team responsible for the work';
COMMENT ON COLUMN work_item.work_items.assignee_principal_id IS 'User or Agent assigned the work, if any';
COMMENT ON COLUMN work_item.work_items.created_at IS 'When the Work Item was created';
COMMENT ON COLUMN work_item.work_items.updated_at IS 'Last change to the Work Item or its criteria';
COMMENT ON COLUMN work_item.work_items.archived_at IS 'When the Work Item was archived, or NULL while active';

CREATE UNIQUE INDEX IF NOT EXISTS idx_work_items_organization ON work_item.work_items(organization_id, id);
CREATE INDEX IF NOT EXISTS idx_work_items_project ON work_item.work_items(organization_id, project_id, id);
CREATE INDEX IF NOT EXISTS idx_work_items_workspace ON work_item.work_items(organization_id, workspace_id, id);
CREATE INDEX IF NOT EXISTS idx_work_items_team ON work_item.work_items(organization_id, owner_team_id, id);
CREATE INDEX IF NOT EXISTS idx_work_items_assignee ON work_item.work_items(organization_id, assignee_principal_id, id) WHERE assignee_principal_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_work_items_status ON work_item.work_items(organization_id, status, id);

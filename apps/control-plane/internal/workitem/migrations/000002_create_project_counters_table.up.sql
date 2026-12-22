CREATE TABLE IF NOT EXISTS work_item.project_counters (
  organization_id VARCHAR(30) NOT NULL,
  project_id VARCHAR(30) NOT NULL,
  last_number BIGINT NOT NULL DEFAULT 0 CHECK (last_number >= 0),
  PRIMARY KEY (organization_id, project_id)
);

COMMENT ON TABLE work_item.project_counters IS 'One counter per Project for allocating Work Item numbers in the creating transaction';
COMMENT ON COLUMN work_item.project_counters.organization_id IS 'Organization that owns the Project';
COMMENT ON COLUMN work_item.project_counters.project_id IS 'Project whose Work Items share the counter';
COMMENT ON COLUMN work_item.project_counters.last_number IS 'Last number allocated, or zero before the first Work Item';

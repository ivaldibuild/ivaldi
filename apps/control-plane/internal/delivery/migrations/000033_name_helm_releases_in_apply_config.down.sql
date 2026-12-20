DROP INDEX IF EXISTS delivery.idx_application_targets_helm_release;

-- Placements deploy as "ivaldi-<application ID>" again; a release named
-- otherwise stays in its namespace and is no longer upgraded.
UPDATE delivery.application_targets
SET apply_config = apply_config - 'release_name'
WHERE apply_config ? 'release_name';

COMMENT ON COLUMN delivery.application_targets.apply_config IS 'How Ivaldi applies a Release when executing: the artifact that holds the deployment definition and the chart''s overlay values files; used only for executed deployments';

-- An apply config now names the Helm release a placement is applied as.
-- Until now it was always "ivaldi-" and the Application's ID, lowercased with
-- underscores as hyphens; existing configs keep that name, so a Deployment
-- after this upgrades the release already there rather than installing
-- another beside it.
UPDATE delivery.application_targets
SET apply_config = apply_config || jsonb_build_object('release_name', 'ivaldi-' || replace(lower(application_id), '_', '-'))
WHERE jsonb_typeof(apply_config) = 'object' AND NOT apply_config ? 'release_name';

-- Applications placed on one Target share its namespace, so two of them
-- applied as one Helm release would upgrade each other's.
CREATE UNIQUE INDEX IF NOT EXISTS idx_application_targets_helm_release
  ON delivery.application_targets(organization_id, target_id, (apply_config->>'release_name'))
  WHERE apply_config IS NOT NULL;

COMMENT ON COLUMN delivery.application_targets.apply_config IS 'How Ivaldi applies a Release when executing: the artifact that holds the deployment definition, the chart''s overlay values files, and the Helm release it is applied as, unique on the target; used only for executed deployments';

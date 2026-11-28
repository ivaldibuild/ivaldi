ALTER INDEX delivery.idx_clusters_runtime_agent RENAME TO idx_clusters_agent;
ALTER TABLE delivery.clusters RENAME COLUMN runtime_agent_last_failure TO agent_last_failure;
ALTER TABLE delivery.clusters RENAME COLUMN runtime_agent_capabilities TO agent_capabilities;
ALTER TABLE delivery.clusters RENAME COLUMN runtime_agent_principal_id TO agent_principal_id;

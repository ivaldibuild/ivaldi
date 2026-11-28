-- "Agent" alone names an Agent, the durable AI identity (ADR 0007). The
-- process that serves a Cluster is its runtime agent (ADR 0018).
ALTER TABLE delivery.clusters RENAME COLUMN agent_principal_id TO runtime_agent_principal_id;
ALTER TABLE delivery.clusters RENAME COLUMN agent_capabilities TO runtime_agent_capabilities;
ALTER TABLE delivery.clusters RENAME COLUMN agent_last_failure TO runtime_agent_last_failure;
ALTER INDEX delivery.idx_clusters_agent RENAME TO idx_clusters_runtime_agent;

COMMENT ON COLUMN delivery.clusters.runtime_agent_principal_id IS 'ID of the IAM workload principal of the cluster''s runtime agent; NULL until enrolled; no cross-capability foreign key';
COMMENT ON COLUMN delivery.clusters.runtime_agent_capabilities IS 'Cluster-wide facts the runtime agent last reported: its version, the Kubernetes version, watch mode, deployers, and secret store kinds and modes';
COMMENT ON COLUMN delivery.clusters.runtime_agent_last_failure IS 'The last refused runtime agent enrolment for this cluster, for the operator: a reason and when; NULL when none';
COMMENT ON COLUMN delivery.clusters.last_reported_at IS 'Timestamp when the cluster''s runtime agent last reported; liveness is the cluster''s, not a target''s';

-- The mode in which a Cluster's runtime agent opens a store with credentials
-- it holds is runtime_agent, not agent, which names an Agent (ADR 0018).
UPDATE credentials.secret_stores
  SET access = jsonb_set(access, '{mode}', '"runtime_agent"')
  WHERE access->>'mode' = 'agent';

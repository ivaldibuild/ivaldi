import type { PoolSummary, SessionSetup, SetupAgent } from './sessions-api';

/** Why the Agent can't run a Session on the pool, or null when it can. */
export function agentProblem(agent: SetupAgent, pool: PoolSummary | null): string | null {
  if (!agent.has_access) {
    return 'It has no role on this Project.';
  }
  if (!agent.model || !agent.model_credential) {
    return 'It has no model yet.';
  }
  const credentials = pool?.model_credentials;
  if (
    pool &&
    pool.online_workers > 0 &&
    credentials &&
    !credentials.includes(agent.model_credential)
  ) {
    return `No worker in ${pool.display_name} has its model credential, “${agent.model_credential}”.`;
  }
  return null;
}

/** Why no Session can start on the pool now, or null when one can. */
export function poolProblem(pool: PoolSummary): string | null {
  if (pool.online_workers === 0) {
    return `No worker is connected to ${pool.display_name}.`;
  }
  // Workers that run no Sessions report no free slots at all.
  if (pool.free_slots === null) {
    return `No worker in ${pool.display_name} is set up to run Sessions.`;
  }
  if (pool.free_slots === 0) {
    return `Every worker in ${pool.display_name} is busy. A Session can start when one is free.`;
  }
  return null;
}

/** The Project's own pool, or the first one the person may choose. */
export function defaultPool(setup: SessionSetup): PoolSummary | null {
  return (
    setup.worker_pools.find((p) => p.id === setup.worker_pool_id) ?? setup.worker_pools[0] ?? null
  );
}

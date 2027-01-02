import type { DefaultAgent, PoolSummary, SessionSetup, SetupAgent } from './sessions-api';

/** Why the Agent can't run a Session on the pool, or null when it can. */
export function agentProblem(
  agent: SetupAgent,
  pool: PoolSummary | null,
  mode = 'direct',
): string | null {
  if (!agent.has_access) {
    return 'It has no role on this Project.';
  }
  if (!agent.model) {
    return 'It has no model yet.';
  }
  if (!agent.model_credential) {
    return 'It has no model credential yet.';
  }
  if (lacksPoolKey(agent, pool)) {
    return `${pool?.display_name} has no key for its model credential, “${agent.model_credential}”.`;
  }
  if (pool?.routes) {
    const routes = pool.routes.filter(
      (r) =>
        !!r.owner_principal_id === !!agent.claude_subscription &&
        r.harness === agent.harness &&
        (!r.credential || r.credential === agent.model_credential) &&
        (!r.provider || agent.model.startsWith(r.provider + '/')) &&
        (mode !== 'plan_first' || r.takes_plans),
    );
    if (!routes.length && agent.claude_subscription)
      return 'No worker has your personal Claude subscription for this configuration.';
    if (!routes.length)
      return 'No worker supports this harness, model credential and Session mode together.';
    if (!routes.some((r) => r.free_slots > 0))
      return 'All workers with this configuration are busy.';
  } else if (agent.claude_subscription && pool?.online_workers) {
    return 'No worker has your personal Claude subscription for this configuration.';
  } else if (agent.harness === 'claude-code' && pool?.online_workers) {
    return 'No worker reports support for Claude Code.';
  }
  return null;
}

/** Whether what stops the Agent is a key the pool can be given. */
export function lacksPoolKey(agent: SetupAgent, pool: PoolSummary | null): boolean {
  return (
    !agent.claude_subscription &&
    !!pool &&
    pool.online_workers > 0 &&
    !!agent.model_credential &&
    !pool.routes?.some((r) => !r.credential || r.credential === agent.model_credential) &&
    !!pool.model_credentials &&
    !pool.model_credentials.includes(agent.model_credential)
  );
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
  if (pool.no_sandbox_key) {
    return `No worker in ${pool.display_name} has the key of its sandbox provider, ${pool.sandbox_provider}.`;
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

/** The setting naming the Agent that works in a Project when nobody picked one. */
export const defaultAgentKey = 'orchestration.default_agent';

/** Why the chosen default Agent can't work in the Project, or null when it can or none is set. */
export function defaultAgentProblem(agent: DefaultAgent): string | null {
  switch (agent.problem) {
    case 'inactive':
      return `${agent.display_name} is suspended, so it can’t start work here.`;
    case 'no_access':
      return `${agent.display_name} has no role on this Project, so it can’t start work here.`;
    case 'no_model':
      return `${agent.display_name} has no model set up, so it can’t start work here.`;
    default:
      return null;
  }
}

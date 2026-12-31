import type { AgentDetail } from '../api/models';
import type { CredentialModels, Worker, WorkerPool } from '../worker-pools/worker-pools-api';

/** How an Agent's Sessions run. */
export type RunConfig = Pick<
  AgentDetail,
  | 'harness'
  | 'claude_subscription'
  | 'model'
  | 'model_credential'
  | 'tools'
  | 'max_turns'
  | 'max_cost'
>;

export const harnesses: { value: RunConfig['harness']; label: string }[] = [
  { value: 'opencode', label: 'OpenCode' },
  { value: 'claude-code', label: 'Claude Code' },
];

export function harnessLabel(harness: RunConfig['harness']): string {
  return harnesses.find((h) => h.value === harness)?.label ?? harness;
}

/** Ivaldi's own tools, by the names an Agent's configuration lists. */
export const ivaldiTools: { name: string; label: string; detail: string }[] = [
  {
    name: 'get_work_item',
    label: 'Read the Work Item',
    detail: 'Reads it again while working, with its acceptance criteria.',
  },
  {
    name: 'update_plan',
    label: 'Report its plan',
    detail: 'Shows its plan, and how far it has come, on the Session’s page.',
  },
  {
    name: 'propose_criterion_met',
    label: 'Propose that a criterion is met',
    detail: 'Gives its evidence. The criterion stays unmet until a person confirms it.',
  },
  {
    name: 'open_pull_request',
    label: 'Open pull requests',
    detail: 'Opens one from the Session’s branch and puts the Work Item in review.',
  },
  {
    name: 'ask_question',
    label: 'Ask questions',
    detail:
      'Stops until a person answers, for up to 24 hours in all. It keeps its place on the worker meanwhile.',
  },
];

/** The tools' labels, in one order; those this version doesn't know come last, by name. */
export function toolLabels(tools: string[]): string[] {
  const known = ivaldiTools.filter((t) => tools.includes(t.name));
  const unknown = tools.filter((name) => !known.some((t) => t.name === name));
  return [...known.map((t) => t.label), ...unknown];
}

const dollars = new Intl.NumberFormat('en-US', {
  style: 'currency',
  currency: 'USD',
  maximumFractionDigits: 6,
});

/** Where a Session is stopped, such as "50 turns or $2.50"; null without limits. */
export function limitWords(run: Pick<RunConfig, 'max_turns' | 'max_cost'>): string | null {
  const limits = [
    ...(run.max_turns > 0
      ? [`${run.max_turns.toLocaleString('en-US')} ${run.max_turns === 1 ? 'turn' : 'turns'}`]
      : []),
    ...(run.max_cost > 0 ? [dollars.format(run.max_cost)] : []),
  ];
  return limits.join(' or ') || null;
}

/** A Worker Pool and what its workers last reported. */
export interface PoolWorkers {
  pool: WorkerPool;
  workers: Worker[];
}

/** Every model credential that any worker last reported, by name. */
export function reportedCredentials(pools: PoolWorkers[]): string[] {
  const names = pools.flatMap((p) => p.workers.flatMap((w) => w.model_credentials ?? []));
  return [...new Set(names)].sort((a, b) => a.localeCompare(b));
}

/** The models of each credential, joined from what several pools' workers list. */
export function modelsByCredential(lists: CredentialModels[]): Map<string, string[]> {
  const models = new Map<string, string[]>();
  for (const { credential, models: listed } of lists) {
    models.set(credential, [...new Set([...(models.get(credential) ?? []), ...listed])]);
  }
  return models;
}

/**
 * The pools whose connected workers have the credential. Any of a pool's workers may take a
 * Session, so a pool where only some have it is listed apart.
 */
export function poolsWith(
  credential: string,
  pools: PoolWorkers[],
  harness: RunConfig['harness'] = 'opencode',
  model = '',
  subscription = false,
) {
  const all: string[] = [];
  const some: string[] = [];
  for (const { pool, workers } of pools) {
    const online = workers.filter((w) => w.online && w.runs_sessions);
    const having = online.filter((w) =>
      w.model_routes
        ? w.model_routes.some(
            (route) =>
              !!route.owner_principal_id === subscription &&
              route.harness === harness &&
              route.credential === credential &&
              (!model || !route.provider || model.startsWith(route.provider + '/')),
          )
        : harness === 'opencode' && w.model_credentials?.includes(credential),
    );
    if (having.length > 0) {
      (having.length === online.length ? all : some).push(pool.display_name);
    }
  }
  return { all, some };
}

/** All but the model, in one line, for a list. */
export function runDetails(run: RunConfig): string {
  const limits = limitWords(run);
  return [
    harnessLabel(run.harness),
    ...(run.claude_subscription ? ['Personal subscription'] : []),
    run.model_credential ? `Credential ${run.model_credential}` : 'No credential',
    run.tools.length === 0
      ? 'No Ivaldi tools'
      : `${run.tools.length} Ivaldi ${run.tools.length === 1 ? 'tool' : 'tools'}`,
    limits ? `Up to ${limits}` : 'No limits',
  ].join(' · ');
}

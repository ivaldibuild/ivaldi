import { EnvironmentProgress, ReleaseProgress, ReleaseProblem } from '../../api/models';

/** Where a Release can be promoted to now. */
export interface Promotion {
  /** The Environments, named for a button: "Production", or "Production EU and Production US". */
  to: string;
  /** The Targets to deploy to, as the Deploy page's `targets` query parameter. */
  targets: string;
}

/** Environments' names joined for a sentence. */
function names(environments: EnvironmentProgress[]): string {
  const all = environments.map((e) => e.display_name);
  return all.length <= 1
    ? (all[0] ?? '')
    : `${all.slice(0, -1).join(', ')} and ${all[all.length - 1]}`;
}

/**
 * Where the Release goes next, or null when there is nowhere, or when it hasn't succeeded anywhere
 * yet: that would be its first Deployment, not a promotion.
 */
export function promotionOf(progress: ReleaseProgress): Promotion | null {
  const environments = progress.phases.flatMap((p) => p.environments);
  const next = environments.filter((e) => progress.next_environment_ids.includes(e.id));
  if (next.length === 0 || !environments.some((e) => e.succeeded)) {
    return null;
  }
  return { to: names(next), targets: next.flatMap((e) => e.promotable_target_ids).join(',') };
}

/** The furthest Environment the Release runs in now, which a promotion starts from. */
export function furthestEnvironment(progress: ReleaseProgress): string | null {
  const running = progress.phases
    .flatMap((p) => p.environments)
    .filter((e) => e.targets.some((t) => t.current));
  return running[running.length - 1]?.id ?? null;
}

const problems: Record<ReleaseProblem, string> = {
  degraded: 'became degraded',
  failed: 'failed to deploy again',
  rolled_back: 'was rolled back',
};

/** What went wrong with the Release in an Environment it had succeeded in, a sentence per Target. */
export function problemsIn(environment: EnvironmentProgress): string[] {
  return environment.targets.flatMap((t) =>
    t.problem
      ? [
          `It was healthy in ${environment.display_name}, but later ${problems[t.problem]} on ${t.display_name}.`,
        ]
      : [],
  );
}

/** What went wrong in the phases before the furthest of the Targets being deployed to. */
export function problemsBefore(progress: ReleaseProgress, targetIds: string[]): string[] {
  const last = progress.phases
    .map((p) => p.environments.some((e) => e.targets.some((t) => targetIds.includes(t.id))))
    .lastIndexOf(true);
  return progress.phases
    .slice(0, Math.max(last, 0))
    .flatMap((p) => p.environments)
    .flatMap(problemsIn);
}

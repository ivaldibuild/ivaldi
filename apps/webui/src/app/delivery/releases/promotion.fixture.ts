import { EnvironmentProgress, ReleaseProgress, ReleaseProblem } from '../../api/models';

/** For specs: a Release healthy in Staging, which can be promoted to Production. */
export function readyForProduction(
  releaseId: string,
  problem: ReleaseProblem | null = null,
): ReleaseProgress {
  const environment = (
    id: string,
    name: string,
    target: EnvironmentProgress['targets'][number],
    promotable: string[],
  ): EnvironmentProgress => ({
    id,
    slug: name.toLowerCase(),
    display_name: name,
    succeeded: promotable.length === 0,
    execution_enabled: true,
    targets: [target],
    promotable_target_ids: promotable,
  });
  return {
    release_id: releaseId,
    lifecycle_id: 'lc_std',
    phases: [
      {
        id: 'ph_1',
        name: 'Testing',
        optional: false,
        status: 'complete',
        reason: '',
        environments: [
          environment(
            'env_stg',
            'Staging',
            {
              id: 'tgt_stg',
              display_name: 'staging-eu-1',
              current: true,
              deployment_id: 'dep_2',
              deployment_status: 'healthy',
              problem,
            },
            [],
          ),
        ],
      },
      {
        id: 'ph_2',
        name: 'Live',
        optional: false,
        status: 'open',
        reason: '',
        environments: [
          environment(
            'env_prd',
            'Production',
            {
              id: 'tgt_prd',
              display_name: 'prod-eu-1',
              current: false,
              deployment_id: null,
              deployment_status: null,
              problem: null,
            },
            ['tgt_prd'],
          ),
        ],
      },
    ],
    next_environment_ids: ['env_prd'],
    reason: '',
  };
}

/** For specs: a Release that has not been deployed, with nothing to say about its phases. */
export function nowhereYet(releaseId: string): ReleaseProgress {
  return {
    release_id: releaseId,
    lifecycle_id: 'lc_std',
    phases: [],
    next_environment_ids: [],
    reason: '',
  };
}

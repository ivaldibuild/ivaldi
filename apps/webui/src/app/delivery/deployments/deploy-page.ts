import { NgTemplateOutlet } from '@angular/common';
import {
  Component,
  computed,
  effect,
  inject,
  input,
  resource,
  signal,
  untracked,
} from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import {
  lucideBan,
  lucideCheck,
  lucideCircleHelp,
  lucideRocket,
  lucideShieldCheck,
  lucideTriangleAlert,
  lucideX,
} from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../../api/api-client';
import {
  Build,
  Deployment,
  DeploymentCheck,
  Environment,
  ReleaseChanges,
  Target,
} from '../../api/models';
import { RequestStatus } from '../../shared/request-status';
import { DeliveryApi } from '../delivery-api';
import { PageHeader } from '../page-header';
import { ProjectsApi } from '../projects-api';
import { problemsBefore } from '../releases/promotion';
import { shortDigest } from '../releases/release-labels';
import { ReleaseVariables } from '../variables/release-variables';
import { VariableChangesList } from '../variables/variable-changes';
import { checkLabel, deploymentStatusLabels, DeploymentStatusBadge } from './deployment-status';

/** What a Target's checks and changes look like while they load and after. */
type Preview =
  | { state: 'loading' }
  | { state: 'ready'; changes: ReleaseChanges; ready: boolean }
  | { state: 'error'; message: string };

/** Whether a chosen Target's Deployment would start, wait, or not be allowed. */
interface Outcome {
  kind: 'starts' | 'approval' | 'blocked' | 'unknown';
  text: string;
}

/** What a Deployment requested now would do on a Target, in a few words. */
function actionLabel(changes: ReleaseChanges): string {
  switch (changes.reason) {
    case 'redeploy':
      return 'Reapply the same version, reading current secrets';
    case 'rollback':
      return 'Roll back to this Release';
    default:
      return changes.current_release_id ? 'Roll out' : 'First deployment';
  }
}

/** Names joined for a sentence: Staging, QA and Production. */
function listOf(names: string[], last = 'and'): string {
  return names.length <= 1
    ? (names[0] ?? '')
    : `${names.slice(0, -1).join(', ')} ${last} ${names[names.length - 1]}`;
}

/**
 * Deploying a published Release: choose the Targets its Application is placed on, see what each
 * would change and the checks it must pass, then deploy. Each Target gets a Deployment of its
 * own, which applies at once or waits for approval.
 */
@Component({
  selector: 'app-deploy-page',
  imports: [
    NgIcon,
    NgTemplateOutlet,
    RouterLink,
    PageHeader,
    DeploymentStatusBadge,
    ReleaseVariables,
    VariableChangesList,
    HlmAlertImports,
    HlmButtonImports,
    HlmSpinnerImports,
  ],
  providers: [
    provideIcons({
      lucideBan,
      lucideCheck,
      lucideCircleHelp,
      lucideRocket,
      lucideShieldCheck,
      lucideTriangleAlert,
      lucideX,
    }),
  ],
  templateUrl: './deploy-page.html',
})
export class DeployPage {
  private readonly api = inject(DeliveryApi);
  private readonly projects = inject(ProjectsApi);
  private readonly router = inject(Router);

  /** The `:id` route parameter: the Release. */
  readonly id = input.required<string>();
  /** The `targets` query parameter: Target IDs to start with chosen, separated by commas. */
  readonly targets = input<string>();

  constructor() {
    // Chooses the Targets the link names, once: after that the choice is the reader's.
    let chosenFor: string | null = null;
    effect(() => {
      const d = this.details.value();
      const wanted = this.targets()?.split(',') ?? [];
      if (!d || d.release.status !== 'published' || chosenFor === d.release.id) {
        return;
      }
      chosenFor = d.release.id;
      untracked(() => {
        const ids = this.groups()
          .flatMap((g) => g.targets.map((t) => t.target.id))
          .filter((id) => wanted.includes(id));
        this.selected.set(ids);
        ids.forEach((id) => void this.preview(id));
      });
    });
  }

  protected readonly details = resource({
    params: () => this.id(),
    loader: async ({ params: id }) => {
      const release = await this.api.release(id);
      const application = await this.api.application(release.application_id);
      const [project, placements, environments, channels, lifecycles, attempts] = await Promise.all(
        [
          this.projects.project(application.project_id),
          this.api.placements(application.id),
          this.api.environments(application.workspace_id),
          this.api.channels(application.id),
          this.api.lifecycles(application.workspace_id),
          this.api.deployments(application.id, { releaseId: id, limit: 100 }),
        ],
      );
      const [targets, versions] = await Promise.all([
        this.api.targetsOf(environments),
        this.api.releaseVersions(
          placements.map((p) => p.current_release_id),
          [release],
        ),
      ]);
      return {
        release,
        application,
        project,
        placements,
        environments,
        channels,
        lifecycles,
        targets,
        versions,
        attempts: attempts.items,
      };
    },
  });

  protected readonly release = computed(() => this.details.value()?.release ?? null);
  protected readonly application = computed(() => this.details.value()?.application ?? null);
  protected readonly project = computed(() => this.details.value()?.project ?? null);
  protected readonly published = computed(() => this.release()?.status === 'published');

  /**
   * The Targets the Application is placed on, by Environment, in the order of the Release's
   * Lifecycle and then any other Environments.
   */
  protected readonly groups = computed(() => {
    const d = this.details.value();
    if (!d) {
      return [];
    }
    const channel = d.channels.find((c) => c.id === d.release.channel_id);
    const lifecycle = d.lifecycles.find((l) => l.id === channel?.lifecycle_id);
    const order = [...(lifecycle?.phases ?? [])]
      .sort((a, b) => a.position - b.position)
      .flatMap((p) => p.environment_ids);
    const rank = (id: string) => (order.includes(id) ? order.indexOf(id) : order.length);
    return [...d.environments]
      .sort((a, b) => rank(a.id) - rank(b.id))
      .map((environment) => ({
        environment,
        inLifecycle: order.includes(environment.id),
        targets: d.placements
          .map((placement) => ({
            placement,
            target: d.targets.find((t) => t.id === placement.target_id),
          }))
          .filter(
            (p): p is { placement: typeof p.placement; target: Target } =>
              p.target?.environment_id === environment.id,
          )
          .map(({ placement, target }) => ({
            target,
            current: placement.current_release_id
              ? (d.versions.get(placement.current_release_id) ?? 'another Release')
              : null,
          })),
      }))
      .filter((g) => g.targets.length > 0);
  });

  protected readonly failure = computed(() => {
    const error = this.details.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  // Choosing Targets, and what each would change.

  protected readonly selected = signal<string[]>([]);
  protected readonly previews = signal<ReadonlyMap<string, Preview>>(new Map());

  protected isSelected(targetId: string): boolean {
    return this.selected().includes(targetId);
  }

  protected toggle(target: Target, event: Event): void {
    const checked = (event.target as HTMLInputElement).checked;
    this.selected.update((ids) =>
      checked ? [...ids, target.id] : ids.filter((id) => id !== target.id),
    );
    if (checked) {
      void this.preview(target.id);
    }
  }

  /** The latest preview asked for each Target, so an earlier answer arriving late is dropped. */
  private readonly asked = new Map<string, number>();
  private asking = 0;

  /**
   * Loads what deploying to the Target would change. A refresh keeps the current preview on
   * screen until the new one arrives.
   */
  private async preview(targetId: string, refresh = false): Promise<void> {
    const ask = ++this.asking;
    this.asked.set(targetId, ask);
    if (!refresh) {
      this.setPreview(targetId, { state: 'loading' });
    }
    try {
      const changes = await this.api.releaseChanges(this.id(), targetId, this.latestSecrets());
      if (this.asked.get(targetId) !== ask) {
        return;
      }
      this.setPreview(targetId, {
        state: 'ready',
        changes,
        ready: changes.checks.every((c) => c.ok),
      });
    } catch (e) {
      if (this.asked.get(targetId) !== ask) {
        return;
      }
      this.setPreview(targetId, {
        state: 'error',
        message: e instanceof ApiError ? e.message : 'Something went wrong.',
      });
    }
  }

  private setPreview(targetId: string, preview: Preview): void {
    this.previews.update((all) => new Map(all).set(targetId, preview));
  }

  /** Each chosen Target with its preview, in the order chosen. */
  protected readonly chosen = computed(() => {
    const targets = this.details.value()?.targets ?? [];
    return this.selected().map((id) => ({
      target: targets.find((t) => t.id === id)!,
      preview: this.previews().get(id) ?? ({ state: 'loading' } as Preview),
    }));
  });

  private readonly progress = resource({
    params: () => this.id(),
    loader: ({ params: id }) => this.api.releaseProgress(id).catch(() => null),
  });

  /** What went wrong with the Release in the Environments before the chosen ones. */
  protected readonly earlierProblems = computed(() => {
    const progress = this.progress.hasValue() ? this.progress.value() : null;
    return progress ? problemsBefore(progress, this.selected()) : [];
  });

  /** A Target can be deployed to only once its checks pass and policy would let the reader. */
  protected readonly blocked = computed(() =>
    this.chosen().some(
      (c) => c.preview.state !== 'ready' || !c.preview.ready || c.preview.changes.approval === null,
    ),
  );

  private environmentOf(target: Target): Environment | undefined {
    return this.details.value()?.environments.find((e) => e.id === target.environment_id);
  }

  protected environmentName(target: Target): string {
    return this.environmentOf(target)?.display_name ?? 'Unknown Environment';
  }

  /**
   * What deploying would do on each chosen Target and whether it starts at once, in one place
   * beside the button: the ones that can't start, or wait, first.
   */
  protected readonly review = computed(() => {
    const rows = this.chosen().map(({ target, preview }) => {
      const row = {
        target,
        environment: this.environmentName(target),
        action: '',
        outcome: { kind: 'unknown', text: 'Approval not known yet' } as Outcome,
      };
      if (preview.state === 'error') {
        row.outcome = { kind: 'unknown', text: 'Couldn’t check this Target' };
      }
      if (preview.state !== 'ready') {
        return row;
      }
      const changes = preview.changes;
      row.action = actionLabel(changes);
      const failed = changes.checks.find((c) => !c.ok);
      if (failed) {
        row.outcome = { kind: 'blocked', text: `Blocked: ${checkLabel(failed).toLowerCase()}` };
      } else if (changes.approval === null) {
        row.outcome = { kind: 'blocked', text: 'You can’t deploy here' };
      } else if (changes.approval.required) {
        row.outcome = {
          kind: 'approval',
          text: changes.approval.reason
            ? `Needs approval: ${changes.approval.reason}`
            : 'Needs approval',
        };
      } else if (changes.approval.exempt) {
        row.outcome = { kind: 'starts', text: 'Starts without approval: an exempt rollback' };
      } else {
        row.outcome = { kind: 'starts', text: 'Starts without approval' };
      }
      return row;
    });
    const rank: Record<Outcome['kind'], number> = {
      blocked: 0,
      unknown: 1,
      approval: 2,
      starts: 3,
    };
    return rows.sort((a, b) => rank[a.outcome.kind] - rank[b.outcome.kind]);
  });

  /** The deploy button names where it deploys: Deploy to Staging and Production. */
  protected readonly deployLabel = computed(() => {
    const chosen = this.chosen();
    const version = this.release()?.version ?? '';
    if (chosen.length <= 1) {
      return `Deploy ${version}`;
    }
    const environments = [...new Set(chosen.map((c) => this.environmentName(c.target)))];
    if (environments.length === 1) {
      return `Deploy to ${chosen.length} Targets in ${environments[0]}`;
    }
    if (environments.length === chosen.length) {
      return `Deploy to ${listOf(environments)}`;
    }
    return `Deploy to ${chosen.length} Targets in ${listOf(environments)}`;
  });

  /** Failed checks first and open, passing ones folded away. */
  protected checksOf(changes: ReleaseChanges): {
    failed: DeploymentCheck[];
    passed: DeploymentCheck[];
  } {
    return {
      failed: changes.checks.filter((c) => !c.ok),
      passed: changes.checks.filter((c) => c.ok),
    };
  }

  /**
   * Why a Target can't be deployed to yet, in one line beside it, and the attempt to look at
   * when it waits on an earlier Environment: its latest Deployment of this Release there.
   */
  protected blockOf(
    target: Target,
    changes: ReleaseChanges,
  ): { text: string; attempt: Deployment | null } | null {
    const failed = changes.checks.find((c) => !c.ok);
    const environment = this.environmentName(target);
    if (!failed) {
      return changes.approval === null
        ? { text: `${environment} blocked: you can’t deploy here.`, attempt: null }
        : null;
    }
    const waitingOn = failed.environment_ids ?? [];
    if (failed.name === 'phase_open' && waitingOn.length > 0) {
      const d = this.details.value();
      const names = waitingOn.map(
        (id) => d?.environments.find((e) => e.id === id)?.display_name ?? 'an earlier Environment',
      );
      const attempt =
        d?.attempts.find((a) => waitingOn.includes(a.environment_id) && a.source === 'executed') ??
        d?.attempts.find((a) => waitingOn.includes(a.environment_id)) ??
        null;
      return {
        text: `${environment} blocked: this Release needs a successful Deployment in ${listOf(names, 'or')} first.`,
        attempt,
      };
    }
    return {
      text: `${environment} blocked: ${failed.reason || checkLabel(failed)}.`,
      attempt: null,
    };
  }

  /** How many chosen Targets' Deployments would wait for a person's approval. */
  protected readonly waiting = computed(
    () =>
      this.chosen().filter(
        (c) => c.preview.state === 'ready' && c.preview.changes.approval?.required,
      ).length,
  );

  /** Whether any chosen Target would be rolled back to this Release. */
  protected readonly rollsBack = computed(() =>
    this.chosen().some(
      (c) => c.preview.state === 'ready' && c.preview.changes.reason === 'rollback',
    ),
  );
  /** For a rollback: read the current secrets instead of the versions the Release last ran with. */
  protected readonly latestSecrets = signal(false);

  /**
   * Switches the latest secrets on or off, and asks again about each rollback, since a rule that
   * lets a rollback start at once does so only when it keeps the secret versions it ran with.
   */
  protected setLatestSecrets(event: Event): void {
    this.latestSecrets.set((event.target as HTMLInputElement).checked);
    for (const { target, preview } of this.chosen()) {
      if (preview.state === 'ready' && preview.changes.reason === 'rollback') {
        void this.preview(target.id, true);
      }
    }
  }

  protected readonly checkLabel = checkLabel;
  protected readonly statusLabels = deploymentStatusLabels;

  protected buildLabel(build: Build | null | undefined): string {
    if (!build) {
      return 'Nothing yet';
    }
    return build.version ?? shortDigest(build.digest);
  }

  protected sameBuild(change: ReleaseChanges['artifacts'][number]): boolean {
    return !!change.previous && change.previous.digest === change.next.digest;
  }

  protected shortCommit(sha: string): string {
    return sha.slice(0, 8);
  }

  // Deploying.

  protected readonly status = new RequestStatus();
  protected readonly deployed = signal<Deployment[]>([]);

  protected targetName(id: string): string {
    return this.details.value()?.targets.find((t) => t.id === id)?.display_name ?? id;
  }

  protected async deploy(): Promise<void> {
    if (this.selected().length === 0 || this.blocked()) {
      return;
    }
    let created: Deployment[] = [];
    const done = await this.status.run(async () => {
      created = await this.api.requestDeployments(this.id(), this.selected(), this.latestSecrets());
    });
    if (!done) {
      return;
    }
    if (created.length === 1) {
      await this.router.navigate(['/deployments', created[0].id]);
      return;
    }
    this.deployed.set(created);
    this.selected.set([]);
  }
}

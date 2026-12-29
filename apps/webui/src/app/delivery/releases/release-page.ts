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
import { RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideArrowUpRight, lucideRocket } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmBadgeImports } from '@spartan-ng/helm/badge';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../../api/api-client';
import { Build, Deployment } from '../../api/models';
import { Copyable } from '../../shared/copyable';
import { formatDayAndTime } from '../../shared/dates';
import { RequestStatus } from '../../shared/request-status';
import { DeliveryApi } from '../delivery-api';
import { PageHeader } from '../page-header';
import { ReleaseVariables } from '../variables/release-variables';
import { DeploymentStatusBadge } from '../deployments/deployment-status';
import { promotionOf } from './promotion';
import { ReleaseProgressView } from './release-progress';
import { channelName, ciProviderLabel, shortDigest } from './release-labels';

/** How many of a Build's reported tags show before the rest fold behind "+N". */
const shownTags = 3;

/** One line of a Release's history: something that happened to it, or one of its Deployments. */
type HistoryEntry =
  | { kind: 'release'; key: string; label: string; at: string; when: string }
  | {
      kind: 'deployment';
      key: string;
      deployment: Deployment;
      environment: string;
      target: string;
      origin: string;
      at: string;
      when: string;
    };

/** One Release: its Channel, its Builds in full, and publishing or withdrawing it. */
@Component({
  selector: 'app-release-page',
  imports: [
    NgIcon,
    RouterLink,
    PageHeader,
    Copyable,
    DeploymentStatusBadge,
    ReleaseProgressView,
    ReleaseVariables,
    HlmAlertImports,
    HlmBadgeImports,
    HlmButtonImports,
    HlmSpinnerImports,
  ],
  providers: [provideIcons({ lucideArrowUpRight, lucideRocket })],
  templateUrl: './release-page.html',
})
export class ReleasePage {
  private readonly api = inject(DeliveryApi);

  /** The `:id` route parameter. */
  readonly id = input.required<string>();

  protected readonly details = resource({
    params: () => this.id(),
    loader: async ({ params: id }) => {
      const release = await this.api.release(id);
      const [application, channels, artifacts] = await Promise.all([
        this.api.application(release.application_id),
        this.api.channels(release.application_id),
        this.api.artifacts(release.application_id),
      ]);
      const environments = await this.api.environments(application.workspace_id, true);
      const targets = await this.api.targetsOf(environments);
      return { release, application, channels, artifacts, environments, targets };
    },
  });

  protected readonly release = computed(() => this.details.value()?.release ?? null);
  protected readonly application = computed(() => this.details.value()?.application ?? null);
  protected readonly channel = computed(() => {
    const d = this.details.value();
    return d ? channelName(d.channels, d.release.channel_id) : '';
  });

  /** Its way through its Lifecycle, read again when it is published or withdrawn. */
  protected readonly progress = resource({
    params: () => {
      const r = this.release();
      return r ? `${r.id} ${r.status}` : undefined;
    },
    loader: ({ params }) => this.api.releaseProgress(params.split(' ')[0]),
  });
  protected readonly promotion = computed(() =>
    this.progress.hasValue() ? promotionOf(this.progress.value()) : null,
  );
  protected readonly progressFailure = computed(() => {
    const error = this.progress.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  protected readonly builds = computed(() => {
    const d = this.details.value();
    if (!d) {
      return [];
    }
    return d.release.builds.map((item) => ({
      artifact:
        d.artifacts.find((a) => a.id === item.artifact_id)?.name ?? item.build.artifact_name,
      build: item.build,
    }));
  });

  // The Release's Deployments, newest first, a page at a time. A failed attempt stays listed
  // after a later success, so the history shows what was tried as well as what runs.
  protected readonly attempts = signal<Deployment[]>([]);
  private attemptsCursor: string | null = null;
  protected readonly moreAttempts = signal(false);
  protected readonly attemptsLoading = signal(false);
  protected readonly attemptsFailure = signal<string | null>(null);

  constructor() {
    // Keyed by ID, so publishing or withdrawing, which reloads the Release, doesn't read them again.
    const shown = computed(() => {
      const r = this.release();
      return r ? `${r.application_id} ${r.id}` : null;
    });
    effect(() => {
      const key = shown();
      if (key) {
        const [applicationId, releaseId] = key.split(' ');
        untracked(() => void this.loadAttempts(applicationId, releaseId, true));
      }
    });
  }

  private async loadAttempts(applicationId: string, releaseId: string, first: boolean) {
    this.attemptsLoading.set(true);
    this.attemptsFailure.set(null);
    try {
      const page = await this.api.deployments(applicationId, {
        releaseId,
        cursor: first ? null : this.attemptsCursor,
      });
      if (this.release()?.id !== releaseId) {
        return;
      }
      this.attempts.update((all) => (first ? page.items : [...all, ...page.items]));
      this.attemptsCursor = page.next_cursor;
      this.moreAttempts.set(page.has_next);
    } catch (e) {
      this.attemptsFailure.set(e instanceof ApiError ? e.message : 'Something went wrong.');
    } finally {
      this.attemptsLoading.set(false);
    }
  }

  protected showMoreAttempts(): void {
    const r = this.release();
    if (r) {
      void this.loadAttempts(r.application_id, r.id, false);
    }
  }

  /**
   * What happened to the Release and each of its Deployments, newest first: where it went, how
   * that ended, and whether Ivaldi deployed it or saw another tool's work.
   */
  protected readonly history = computed((): HistoryEntry[] => {
    const d = this.details.value();
    if (!d) {
      return [];
    }
    const r = d.release;
    const own = [
      { label: 'Created', at: r.created_at },
      { label: 'Published', at: r.published_at },
      { label: 'Withdrawn', at: r.withdrawn_at },
    ]
      .filter((e): e is { label: string; at: string } => e.at !== null)
      .map((e): HistoryEntry => ({
        kind: 'release',
        key: e.label,
        label: e.label,
        at: e.at,
        when: formatDayAndTime(e.at),
      }));
    const deployments = this.attempts().map((deployment): HistoryEntry => ({
      kind: 'deployment',
      key: deployment.id,
      deployment,
      environment:
        d.environments.find((e) => e.id === deployment.environment_id)?.display_name ??
        'Unknown Environment',
      target:
        d.targets.find((t) => t.id === deployment.target_id)?.display_name ?? 'Unknown Target',
      origin:
        deployment.source === 'observed' ? 'Observed from another tool' : 'Deployed by Ivaldi',
      at: deployment.requested_at,
      when: formatDayAndTime(deployment.requested_at),
    }));
    return [...own, ...deployments].sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
  });

  protected readonly failure = computed(() => {
    const error = this.details.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  protected readonly shortDigest = shortDigest;
  protected readonly ciProviderLabel = ciProviderLabel;
  protected readonly shownTags = shownTags;

  protected shortCommit(build: Build): string {
    return build.commit_sha?.slice(0, 7) ?? '';
  }

  /** The CI run as a link when it is one. */
  protected ciRunLink(build: Build): string | null {
    return build.ci_run_ref && /^https?:\/\//.test(build.ci_run_ref) ? build.ci_run_ref : null;
  }

  protected builtAt(build: Build): string {
    return build.built_at ? formatDayAndTime(build.built_at) : '—';
  }

  // Publishing and withdrawing.
  protected readonly action = new RequestStatus();
  protected readonly confirmingWithdraw = signal(false);

  protected async publish(): Promise<void> {
    if (await this.action.run(() => this.api.publishRelease(this.id()))) {
      this.details.reload();
    }
  }

  protected async withdraw(): Promise<void> {
    if (await this.action.run(() => this.api.withdrawRelease(this.id()))) {
      this.confirmingWithdraw.set(false);
      this.details.reload();
    }
  }
}

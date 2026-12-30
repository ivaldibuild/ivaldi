import { Component, computed, inject, input, output, resource } from '@angular/core';
import { RouterLink } from '@angular/router';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../../api/api-client';
import { Application, Deployment } from '../../api/models';
import { formatDayAndTime } from '../../shared/dates';
import { DeliveryApi } from '../delivery-api';
import { furthestEnvironment, Promotion, promotionOf } from '../releases/promotion';
import { DeploymentStatusBadge } from '../deployments/deployment-status';

/** How many Deployments "Recent activity" lists. */
const recentCount = 5;

/** What an Application's page needs to know from the Overview's reads, such as tab counts. */
export interface OverviewCounts {
  deployments: number;
  releases: number;
}

/**
 * An Application's current state first: for each Environment it is placed in, what runs on each
 * Target, how healthy it is, and where it came from; then its latest Deployments. A Deployment
 * that failed but has since been replaced is labelled as an earlier failure, never as the
 * Target's health now.
 */
@Component({
  selector: 'app-application-overview',
  imports: [RouterLink, DeploymentStatusBadge, HlmSpinnerImports],
  template: `
    @if (failure(); as message) {
      <p class="text-destructive-text text-sm" role="alert">
        What runs where didn't load: {{ message }}
      </p>
    } @else if (!state.hasValue()) {
      <p class="text-muted-foreground flex items-center gap-3 text-sm" role="status">
        <hlm-spinner aria-hidden="true" /> Loading what runs where…
      </p>
    } @else {
      <div class="flex flex-col gap-8">
        @if (environments().length === 0) {
          <p class="text-muted-foreground border-border border border-dashed p-6 text-sm">
            {{ application().display_name }} isn't placed on any Target yet. Place it under
            <button type="button" class="text-primary-text underline" (click)="configure.emit()">
              Configuration</button
            >.
          </p>
        } @else {
          <ul
            class="grid gap-4 sm:grid-cols-2 xl:grid-cols-3"
            aria-label="What runs in each Environment"
          >
            @for (environment of environments(); track environment.id) {
              <li class="border-border flex min-w-0 flex-col gap-3 border p-4">
                <h3 class="text-muted-foreground text-xs font-semibold tracking-[0.12em] uppercase">
                  {{ environment.name }}
                </h3>
                @for (target of environment.targets; track target.id) {
                  <div class="flex min-w-0 flex-col gap-1">
                    @if (target.status) {
                      <app-deployment-status class="self-start" [status]="target.status" />
                    }
                    @if (target.version && target.deploymentId) {
                      <a
                        class="text-heading text-lg font-semibold break-all"
                        [routerLink]="['/deployments', target.deploymentId]"
                        >{{ target.version }}</a
                      >
                    } @else {
                      <span class="text-heading font-semibold">No deployment recorded</span>
                    }
                    <span class="text-muted-foreground text-[13px] break-all">{{
                      target.name
                    }}</span>
                    @if (target.origin) {
                      <span class="text-muted-foreground text-[13px]">{{ target.origin }}</span>
                    }
                    @if (target.promotion; as next) {
                      <a
                        class="text-[13px] font-semibold"
                        [routerLink]="['/releases', target.releaseId, 'deploy']"
                        [queryParams]="{ targets: next.targets }"
                        [attr.aria-label]="'Promote ' + target.version + ' to ' + next.to"
                        >Promote to {{ next.to }} →</a
                      >
                    }
                    @if (!target.deploymentId && latestPublished(); as release) {
                      <a class="text-[13px]" [routerLink]="['/releases', release.id, 'deploy']"
                        >Review deploying {{ release.version }} →</a
                      >
                    }
                  </div>
                }
              </li>
            }
          </ul>
        }

        <section aria-labelledby="activity-heading" class="flex flex-col gap-3">
          <h3 id="activity-heading" class="text-heading font-semibold">Recent activity</h3>
          @if (recent().length === 0) {
            <p class="text-muted-foreground text-sm">Nothing has been deployed yet.</p>
          } @else {
            <ol class="border-border flex flex-col border">
              @for (item of recent(); track item.deployment.id) {
                <li
                  class="border-border flex flex-wrap items-center gap-x-3 gap-y-1 border-b px-4 py-3 text-sm last:border-b-0"
                >
                  <span class="text-muted-foreground w-40 shrink-0 text-[13px]">{{
                    item.when
                  }}</span>
                  @if (item.earlierFailure) {
                    <span class="text-muted-foreground border-border border px-1.5 text-[12px]"
                      >Earlier failure</span
                    >
                  } @else {
                    <app-deployment-status [status]="item.deployment.status" />
                  }
                  <a class="min-w-0" [routerLink]="['/deployments', item.deployment.id]">
                    {{ item.version }} to {{ item.where }}
                  </a>
                  @if (item.deployment.source === 'observed') {
                    <span class="text-muted-foreground text-[13px]"
                      >Observed from another tool</span
                    >
                  }
                </li>
              }
            </ol>
          }
        </section>
      </div>
    }
  `,
})
export class ApplicationOverview {
  private readonly api = inject(DeliveryApi);

  readonly application = input.required<Application>();
  /** Asks the page to show its Configuration tab, where placements are made. */
  readonly configure = output();
  /** The totals the page's tabs show, once they are known. */
  readonly counted = output<OverviewCounts>();

  protected readonly state = resource({
    params: () => this.application(),
    loader: async ({ params: application }) => {
      const [runsOn, deployments, releases] = await Promise.all([
        this.api.runsOn(application.workspace_id, { projectId: application.project_id }),
        this.api.deployments(application.id, { limit: 20 }),
        this.api.releases(application.id, { limit: 50 }),
      ]);
      this.counted.emit({ deployments: deployments.total_count, releases: releases.total_count });
      const versions = await this.api.releaseVersions(
        deployments.items.slice(0, recentCount).map((d) => d.release_id),
        releases.items,
      );
      return {
        environments: runsOn.environments,
        targets: runsOn.items.find((i) => i.application.id === application.id)?.targets ?? [],
        deployments: deployments.items,
        releases: releases.items,
        versions,
      };
    },
  });

  protected readonly failure = computed(() => {
    const error = this.state.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  /**
   * Where each Release running now can be promoted to, by the Environment to offer it in and the
   * Release. Without an answer for a Release, the page just doesn't offer to promote it.
   */
  protected readonly promotions = resource({
    params: () => {
      const ids = this.state
        .value()
        ?.targets.map((t) => t.release_id)
        .filter((id) => id !== null);
      return ids ? [...new Set(ids)] : undefined;
    },
    loader: async ({ params: ids }) => {
      const found = new Map<string, Promotion>();
      await Promise.all(
        ids.map(async (id) => {
          const progress = await this.api.releaseProgress(id).catch(() => null);
          const next = progress && promotionOf(progress);
          if (next) {
            found.set(`${furthestEnvironment(progress)} ${id}`, next);
          }
        }),
      );
      return found;
    },
  });

  private deploymentById(id: string | null): Deployment | undefined {
    return id ? this.state.value()?.deployments.find((d) => d.id === id) : undefined;
  }

  /** Each Environment the Application is placed in, in the Workspace's order, with its Targets. */
  protected readonly environments = computed(() => {
    const s = this.state.value();
    if (!s) {
      return [];
    }
    const promotions = this.promotions.hasValue()
      ? this.promotions.value()
      : new Map<string, Promotion>();
    return s.environments
      .map((environment) => ({
        id: environment.id,
        name: environment.display_name,
        targets: s.targets
          .filter((t) => t.environment_id === environment.id)
          .map((t, i, all) => {
            // A Release running on several Targets here is offered once.
            const first = all.findIndex((other) => other.release_id === t.release_id) === i;
            const deployment = this.deploymentById(t.deployment_id);
            const origin = deployment
              ? `${deployment.source === 'observed' ? 'Observed from another tool' : 'Deployed by Ivaldi'} · ${formatDayAndTime(deployment.requested_at)}`
              : '';
            return {
              id: t.target_id,
              name: t.target_display_name,
              version: t.release_version,
              status: t.deployment_status,
              deploymentId: t.deployment_id,
              releaseId: t.release_id,
              promotion: (first && promotions.get(`${environment.id} ${t.release_id}`)) || null,
              origin,
            };
          }),
      }))
      .filter((e) => e.targets.length > 0);
  });

  /** The newest published Release, to offer where nothing is deployed. */
  protected readonly latestPublished = computed(
    () => this.state.value()?.releases.find((r) => r.status === 'published') ?? null,
  );

  protected readonly recent = computed(() => {
    const s = this.state.value();
    if (!s) {
      return [];
    }
    const current = new Set(s.targets.map((t) => t.deployment_id).filter(Boolean));
    const where = (d: Deployment) => {
      const environment = s.environments.find((e) => e.id === d.environment_id)?.display_name;
      const target = s.targets.find((t) => t.target_id === d.target_id)?.target_display_name;
      return [environment, target].filter(Boolean).join(' · ') || 'a Target';
    };
    return s.deployments.slice(0, recentCount).map((deployment) => ({
      deployment,
      when: formatDayAndTime(deployment.requested_at),
      version: s.versions.get(deployment.release_id) ?? 'A Release',
      where: where(deployment),
      earlierFailure:
        (deployment.status === 'failed' || deployment.status === 'degraded') &&
        !current.has(deployment.id),
    }));
  });
}

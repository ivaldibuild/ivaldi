import { Component, computed, inject, input, resource } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucidePlus } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../../api/api-client';
import {
  DeploymentStatus,
  Environment,
  RunsOnApplication,
  WorkspaceRunsOn,
} from '../../api/models';
import { ApplicationGrid, GridGroup, runsOnGroups } from '../application-grid';
import { DeliveryApi } from '../delivery-api';
import { PageHeader } from '../page-header';
import { WorkspaceContext } from '../workspace-context';

/** The status filter's choices, each a group of Deployment statuses. */
export const statusFilters: { value: string; label: string; statuses: DeploymentStatus[] }[] = [
  { value: 'healthy', label: 'Healthy', statuses: ['healthy'] },
  { value: 'failing', label: 'Failed or degraded', statuses: ['failed', 'degraded'] },
  {
    value: 'moving',
    label: 'In progress',
    statuses: ['pending', 'applying', 'progressing'],
  },
  { value: 'waiting', label: 'Waiting for approval', statuses: ['awaiting_approval'] },
];

/**
 * The Workspace at a glance: one row per Application and one column per Environment, with the
 * version and Deployment status current on each Target and a link to that Deployment. Search,
 * Team, Environment and status filters, and whether to show Applications with nothing deployed,
 * live in the address, so Back and a shared link keep them.
 */
@Component({
  selector: 'app-dashboard-page',
  imports: [
    RouterLink,
    NgIcon,
    ApplicationGrid,
    PageHeader,
    HlmAlertImports,
    HlmButtonImports,
    HlmInputImports,
    HlmSpinnerImports,
  ],
  providers: [provideIcons({ lucidePlus })],
  templateUrl: './dashboard-page.html',
})
export class DashboardPage {
  private readonly api = inject(DeliveryApi);
  private readonly router = inject(Router);
  protected readonly context = inject(WorkspaceContext);

  // Query parameters, bound by the router.
  /** Searches Application names and addresses. */
  readonly q = input<string | undefined>();
  /** An owning Team's ID. */
  readonly team = input<string | undefined>();
  /** An Environment's ID: only its column shows. */
  readonly env = input<string | undefined>();
  /** One of `statusFilters`. */
  readonly status = input<string | undefined>();
  /** `all` shows Applications with nothing deployed too. */
  readonly show = input<string | undefined>();

  protected readonly statusFilters = statusFilters;

  protected readonly overview = resource({
    params: () => this.context.current()?.id,
    loader: ({ params: workspaceId }) => this.api.runsOn(workspaceId),
  });

  private readonly runsOn = computed<WorkspaceRunsOn | null>(() => this.overview.value() ?? null);

  /** Every Environment, for the filter. */
  protected readonly allEnvironments = computed<Environment[]>(
    () => this.runsOn()?.environments ?? [],
  );

  /** The owning Teams of the Workspace's Applications, by name, for the filter. */
  protected readonly teams = computed(() => {
    const teams = new Map<string, string>();
    for (const item of this.runsOn()?.items ?? []) {
      teams.set(item.owner_team.id, item.owner_team.display_name);
    }
    return [...teams]
      .map(([id, name]) => ({ id, name }))
      .sort((a, b) => a.name.localeCompare(b.name));
  });

  /** The columns: every Environment, or the one chosen. */
  protected readonly environments = computed(() => {
    const env = this.env();
    const all = this.allEnvironments();
    return env ? all.filter((e) => e.id === env) : all;
  });

  /** Whether anything in the Workspace has a Deployment recorded. */
  private readonly anyDeployed = computed(() =>
    (this.runsOn()?.items ?? []).some((i) => i.targets.some((t) => t.deployment_id)),
  );

  /**
   * Only Applications with a Deployment in a shown Environment, unless asked for all or nothing
   * is deployed yet, when there would be nothing to show.
   */
  protected readonly deployedOnly = computed(() => this.show() !== 'all' && this.anyDeployed());

  /** The Applications the filters keep, with only the shown Environments' Targets. */
  private readonly kept = computed<RunsOnApplication[]>(() => {
    const shown = new Set(this.environments().map((e) => e.id));
    const search = (this.q() ?? '').trim().toLowerCase();
    const team = this.team();
    const statuses = statusFilters.find((f) => f.value === this.status())?.statuses;
    return (this.runsOn()?.items ?? [])
      .map((item) => ({
        ...item,
        targets: item.targets.filter((t) => shown.has(t.environment_id)),
      }))
      .filter(
        (item) =>
          !search ||
          item.application.display_name.toLowerCase().includes(search) ||
          item.application.slug.toLowerCase().includes(search),
      )
      .filter((item) => !team || item.owner_team.id === team)
      .filter(
        (item) =>
          !statuses ||
          item.targets.some((t) => t.deployment_status && statuses.includes(t.deployment_status)),
      )
      .filter((item) => !this.deployedOnly() || item.targets.some((t) => t.deployment_id));
  });

  protected readonly groups = computed<GridGroup[]>(() => {
    const page = this.runsOn();
    return page
      ? runsOnGroups({ ...page, items: this.kept(), environments: this.environments() })
      : [];
  });

  protected readonly total = computed(() => this.runsOn()?.items.length ?? 0);
  protected readonly shownCount = computed(() => this.kept().length);

  /**
   * Over the Applications kept, by Environment: how many are healthy there, how many are failing,
   * and how many have no Deployment recorded in Ivaldi there.
   */
  protected readonly summary = computed(() => {
    let healthy = 0;
    let failing = 0;
    let none = 0;
    for (const item of this.kept()) {
      for (const environment of this.environments()) {
        const here = item.targets.filter((t) => t.environment_id === environment.id);
        if (!here.some((t) => t.deployment_id)) {
          none++;
        } else if (
          here.some((t) => t.deployment_status === 'failed' || t.deployment_status === 'degraded')
        ) {
          failing++;
        } else if (here.some((t) => t.deployment_status === 'healthy')) {
          healthy++;
        }
      }
    }
    return { healthy, failing, none };
  });

  protected readonly filtered = computed(
    () => !!(this.q() || this.team() || this.env() || this.status()),
  );

  protected readonly failure = computed(() => {
    const error = this.overview.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  /** Sets one filter in the address; an empty value removes it. */
  protected setFilter(name: 'q' | 'team' | 'env' | 'status' | 'show', value: string): void {
    void this.router.navigate([], {
      queryParams: { [name]: value || null },
      queryParamsHandling: 'merge',
      replaceUrl: true,
    });
  }

  protected search(event: Event): void {
    event.preventDefault();
    const input = (event.target as HTMLFormElement).elements.namedItem('q') as HTMLInputElement;
    this.setFilter('q', input.value.trim());
  }

  protected choose(name: 'team' | 'env' | 'status', event: Event): void {
    this.setFilter(name, (event.target as HTMLSelectElement).value);
  }

  protected toggleDeployedOnly(event: Event): void {
    this.setFilter('show', (event.target as HTMLInputElement).checked ? '' : 'all');
  }

  protected clearFilters(): void {
    void this.router.navigate([], { queryParams: {}, replaceUrl: true });
  }
}

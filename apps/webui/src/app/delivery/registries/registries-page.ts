import { Component, computed, inject, resource, signal } from '@angular/core';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucidePlus } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmBadgeImports } from '@spartan-ng/helm/badge';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../../api/api-client';
import { Environment, Registry, RuntimeAgentChartSources } from '../../api/models';
import { PermissionsApi } from '../../api/permissions-api';
import { RequestStatus } from '../../shared/request-status';
import { DeliveryApi } from '../delivery-api';
import { PageHeader } from '../page-header';
import { WorkspaceContext } from '../workspace-context';
import { RegistriesApi } from './registries-api';
import { RegistryForm } from './registry-form';
import {
  chartNamePrefix,
  chartSourceWarnings,
  chartSourceWarningText,
  registryKindLabel,
} from './registry-kinds';

/**
 * The Workspace's Registries: where its artifacts' Builds are published, an OCI registry or a
 * classic Helm chart repository. Clusters pull images with their own credentials; a Registry
 * says where the runtime agent fetches a chart from, and how an artifact kept there is named.
 */
@Component({
  selector: 'app-registries-page',
  imports: [
    NgIcon,
    PageHeader,
    RegistryForm,
    HlmAlertImports,
    HlmBadgeImports,
    HlmButtonImports,
    HlmSpinnerImports,
  ],
  providers: [provideIcons({ lucidePlus })],
  templateUrl: './registries-page.html',
})
export class RegistriesPage {
  private readonly api = inject(RegistriesApi);
  private readonly delivery = inject(DeliveryApi);
  private readonly permissions = inject(PermissionsApi);
  protected readonly context = inject(WorkspaceContext);

  protected readonly data = resource({
    params: () => this.context.current()?.id,
    loader: async ({ params: workspaceId }) => {
      const [registries, granted, agents, environments] = await Promise.all([
        this.api.list(workspaceId, true),
        this.permissions.granted(workspaceId, ['registry.manage']).catch(() => new Set()),
        // Only warnings depend on these, so the Registries still show without them.
        this.api.runtimeAgents(workspaceId).catch((): RuntimeAgentChartSources[] => []),
        this.delivery.environments(workspaceId).catch((): Environment[] => []),
      ]);
      return { registries, agents, environments, canManage: granted.has('registry.manage') };
    },
  });

  private readonly loaded = computed(() => (this.data.hasValue() ? this.data.value() : undefined));
  protected readonly canManage = computed(() => this.loaded()?.canManage ?? false);
  /** Where the runtime agents serving the Workspace fetch charts from. */
  protected readonly agents = computed(() => this.loaded()?.agents ?? []);
  protected readonly environments = computed(() => this.loaded()?.environments ?? []);
  protected readonly registries = computed(() =>
    (this.loaded()?.registries ?? []).map((registry) => ({
      registry,
      kind: registryKindLabel(registry.kind),
      archived: registry.deleted_at !== null,
      chartNames: registry.kind === 'helm_http' ? chartNamePrefix(registry.url) + '<chart>' : null,
      // An archived Registry still serves the artifacts that use it, so it keeps its warnings.
      warnings: chartSourceWarnings(registry.kind, this.agents()).map((w) =>
        chartSourceWarningText(w, (id) => this.environmentName(id)),
      ),
    })),
  );

  private environmentName(id: string): string {
    return this.environments().find((e) => e.id === id)?.display_name ?? id;
  }

  protected readonly failure = computed(() => {
    const error = this.data.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  // Adding a Registry, or changing one: one form is open at a time.
  protected readonly adding = signal(false);
  protected readonly editing = signal<string | null>(null);

  protected startAdding(): void {
    this.editing.set(null);
    this.adding.set(true);
  }

  protected startEditing(id: string): void {
    this.adding.set(false);
    this.confirming.set(null);
    this.editing.set(id);
  }

  protected saved(): void {
    this.adding.set(false);
    this.editing.set(null);
    this.data.reload();
  }

  // Archiving a Registry, after a confirmation, or restoring one.
  protected readonly confirming = signal<string | null>(null);
  protected readonly archiveStatus = new RequestStatus();

  protected confirm(id: string): void {
    this.archiveStatus.error.set(null);
    this.editing.set(null);
    this.confirming.set(id);
  }

  protected async archive(registry: Registry): Promise<void> {
    if (await this.archiveStatus.run(() => this.api.archive(registry.id))) {
      this.confirming.set(null);
      this.data.reload();
    }
  }

  protected async restore(registry: Registry): Promise<void> {
    if (await this.archiveStatus.run(() => this.api.restore(registry.id))) {
      this.data.reload();
    }
  }
}

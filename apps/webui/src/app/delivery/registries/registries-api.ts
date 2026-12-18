import { inject, Service } from '@angular/core';
import { ApiClient } from '../../api/api-client';
import { Registry, RegistryKind, RuntimeAgentChartSources } from '../../api/models';

/** The Workspace's Registries: where its artifacts' Builds are published. */
@Service()
export class RegistriesApi {
  private readonly api = inject(ApiClient);

  list(workspaceId: string, includeArchived = false): Promise<Registry[]> {
    const query = includeArchived ? '?include_archived=true' : '';
    return this.api.list(`/workspaces/${workspaceId}/registries${query}`);
  }

  /** Where the runtime agents of the Clusters serving the Workspace's Environments fetch charts from. */
  runtimeAgents(workspaceId: string): Promise<RuntimeAgentChartSources[]> {
    return this.api.get(`/workspaces/${workspaceId}/registries/runtime-agents`);
  }

  create(
    workspaceId: string,
    registry: { display_name: string; kind: RegistryKind; url: string },
  ): Promise<Registry> {
    return this.api.send('POST', `/workspaces/${workspaceId}/registries`, registry);
  }

  /** Renames a Registry or moves it to a new address; its kind never changes. */
  update(id: string, changes: { display_name?: string; url?: string }): Promise<Registry> {
    return this.api.send('PATCH', `/registries/${id}`, changes);
  }

  archive(id: string): Promise<Registry> {
    return this.api.send('POST', `/registries/${id}/archive`);
  }

  restore(id: string): Promise<Registry> {
    return this.api.send('POST', `/registries/${id}/restore`);
  }
}

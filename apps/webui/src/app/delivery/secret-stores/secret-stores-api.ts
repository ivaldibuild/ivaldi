import { inject, Service } from '@angular/core';
import { ApiClient } from '../../api/api-client';
import {
  Federation,
  MintingCredential,
  RuntimeAgentSecrets,
  SecretStore,
  SecretStoreKind,
  WorkerPoolRef,
} from '../../api/models';

/** What a Secret Store is made from: where it is, how it is opened, and who may read it. */
export interface SecretStoreFields {
  display_name: string;
  kind: SecretStoreKind;
  settings?: SecretStore['settings'];
  access?: SecretStore['access'];
  /** The Environments whose Deployments may read the store; all of the Workspace's when empty. */
  environment_ids: string[];
}

/** The Workspace's Secret Stores: where runtime agents read secret variables from. */
@Service()
export class SecretStoresApi {
  private readonly api = inject(ApiClient);

  list(workspaceId: string): Promise<SecretStore[]> {
    return this.api.get(`/workspaces/${workspaceId}/secret-stores`);
  }

  /** What the runtime agents of the Clusters serving the Workspace's Environments can open stores with. */
  runtimeAgents(workspaceId: string): Promise<RuntimeAgentSecrets[]> {
    return this.api.get(`/workspaces/${workspaceId}/secret-stores/runtime-agents`);
  }

  /** The issuer federated stores trust, as the control plane signs with it. */
  federation(): Promise<Federation> {
    return this.api.get('/secret-stores/federation');
  }

  create(workspaceId: string, store: SecretStoreFields): Promise<SecretStore> {
    return this.api.send('POST', `/workspaces/${workspaceId}/secret-stores`, store);
  }

  /** Changes a store's name, settings, access, or Environments; its kind never changes. */
  update(id: string, changes: Omit<SecretStoreFields, 'kind'>): Promise<SecretStore> {
    return this.api.send('PATCH', `/secret-stores/${id}`, changes);
  }

  /** The Worker Pools whose workers read keys from the store. */
  workerPools(id: string): Promise<WorkerPoolRef[]> {
    return this.api.get(`/secret-stores/${id}/worker-pools`);
  }

  archive(id: string): Promise<SecretStore> {
    return this.api.send('POST', `/secret-stores/${id}/archive`);
  }

  /** Sets or replaces a brokered store's minting credential, which is never read back. */
  setCredential(id: string, credential: MintingCredential): Promise<SecretStore> {
    return this.api.send('PUT', `/secret-stores/${id}/credential`, credential);
  }

  removeCredential(id: string): Promise<SecretStore> {
    return this.api.send('DELETE', `/secret-stores/${id}/credential`);
  }
}

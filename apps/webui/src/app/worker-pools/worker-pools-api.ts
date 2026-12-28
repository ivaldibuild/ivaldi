import { inject, Service } from '@angular/core';
import { ApiClient } from '../api/api-client';
import type { components } from '../api/schema.gen';

type Schemas = components['schemas'];

export type WorkerPool = Schemas['WorkerPoolSnapshot'];
export type IssuedWorkerEnrolment = Schemas['IssuedWorkerEnrolment'];
export type PoolKeyList = Schemas['PoolKeyList'];
export type PoolKey = Schemas['PoolKeyDetails'];
/** The models that a model credential's key can use, as an Agent names them. */
export type CredentialModels = Schemas['CredentialModels'];
/** Where a key is kept and, for a model credential, where it is sent. */
export type KeyLocation = Omit<Schemas['PoolKeyLocation'], '$schema'>;
export type NewPoolKey = Omit<Schemas['NewPoolKey'], '$schema'>;
export type Worker = Omit<Schemas['Worker'], 'model_credentials' | 'pool_keys'> & {
  /** Null for a worker that can't read the pool's keys and needs an update. */
  pool_keys: Schemas['PoolKeysReport'] | null;
  /** Null when the worker does not say which credentials it has. */
  model_credentials: string[] | null;
};

const pool = (id: string) => `/worker-pools/${encodeURIComponent(id)}`;

/** The Organisation's Worker Pools, and the workers enrolled into each. */
@Service()
export class WorkerPoolsApi {
  private readonly api = inject(ApiClient);

  list(includeArchived = false): Promise<WorkerPool[]> {
    const query = new URLSearchParams({ limit: '100' });
    if (includeArchived) {
      query.set('include_archived', 'true');
    }
    return this.api.list(`/worker-pools?${query}`);
  }

  get(id: string): Promise<WorkerPool> {
    return this.api.get(pool(id));
  }

  create(displayName: string, sandboxProvider: string): Promise<WorkerPool> {
    return this.api.send('POST', '/worker-pools', {
      display_name: displayName,
      sandbox_provider: sandboxProvider,
    });
  }

  rename(id: string, displayName: string): Promise<WorkerPool> {
    return this.api.send('PATCH', pool(id), { display_name: displayName });
  }

  archive(id: string, archive: boolean): Promise<WorkerPool> {
    return this.api.send('POST', `${pool(id)}/${archive ? 'archive' : 'restore'}`);
  }

  workers(id: string): Promise<Worker[]> {
    return this.api.get(`${pool(id)}/workers`);
  }

  /** The models that the keys of the pool's connected workers can use. */
  models(id: string): Promise<CredentialModels[]> {
    return this.api.get(`${pool(id)}/models`);
  }

  /** Where the pool's keys are kept, never the keys. */
  keys(id: string): Promise<PoolKeyList> {
    return this.api.get(`${pool(id)}/keys`);
  }

  createKey(id: string, key: NewPoolKey): Promise<PoolKey> {
    return this.api.send('POST', `${pool(id)}/keys`, key);
  }

  updateKey(id: string, keyId: string, location: KeyLocation): Promise<PoolKey> {
    return this.api.send('PUT', `${pool(id)}/keys/${encodeURIComponent(keyId)}`, location);
  }

  removeKey(id: string, keyId: string): Promise<void> {
    return this.api.send('DELETE', `${pool(id)}/keys/${encodeURIComponent(keyId)}`);
  }

  /** A token that enrols one worker, once. It is not shown again. */
  enrol(id: string): Promise<IssuedWorkerEnrolment> {
    return this.api.send('POST', `${pool(id)}/enrolments`);
  }
}

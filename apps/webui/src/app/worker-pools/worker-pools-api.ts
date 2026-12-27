import { inject, Service } from '@angular/core';
import { ApiClient } from '../api/api-client';
import type { components } from '../api/schema.gen';

type Schemas = components['schemas'];

export type WorkerPool = Schemas['WorkerPoolSnapshot'];
export type IssuedWorkerEnrolment = Schemas['IssuedWorkerEnrolment'];
export type Worker = Omit<Schemas['Worker'], 'model_credentials'> & {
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

  /** A token that enrols one worker, once. It is not shown again. */
  enrol(id: string): Promise<IssuedWorkerEnrolment> {
    return this.api.send('POST', `${pool(id)}/enrolments`);
  }
}

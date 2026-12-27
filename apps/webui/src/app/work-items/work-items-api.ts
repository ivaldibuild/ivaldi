import { inject, Service } from '@angular/core';
import { ApiClient } from '../api/api-client';
import type { components } from '../api/schema.gen';

type Schemas = components['schemas'];
export type WorkItem = Schemas['WorkItemSnapshot'];
export type Criterion = Schemas['AcceptanceCriterionSnapshot'];
export type EvidenceKind = NonNullable<Criterion['evidence']>['kind'];
export type Status = WorkItem['status'];
export type WorkItemChanges = Schemas['UpdateWorkItemRequestBody'];
export type NewWorkItem = Schemas['CreateWorkItemRequestBody'];

export interface Filters {
  status: string;
  team: string;
  assignee: string;
  archived: boolean;
  next: string;
  previous: string;
}

const collection = (project: string) => `/projects/${encodeURIComponent(project)}/work-items`;
const item = (id: string) => `/work-items/${encodeURIComponent(id)}`;
const criterion = (id: string, cid: string) => `${item(id)}/criteria/${encodeURIComponent(cid)}`;

@Service()
export class WorkItemsApi {
  private readonly api = inject(ApiClient);

  list(project: string, filters: Filters): Promise<Schemas['ResultWorkItemSnapshot']> {
    const query = new URLSearchParams({ sort_by: 'updated_at', sort_order: 'desc', limit: '25' });
    if (filters.status) query.set('status', filters.status);
    if (filters.team) query.set('owner_team_id', filters.team);
    if (filters.assignee) query.set('assignee_principal_id', filters.assignee);
    if (filters.archived) query.set('include_archived', 'true');
    if (filters.next) query.set('next_cursor', filters.next);
    else if (filters.previous) query.set('previous_cursor', filters.previous);
    return this.api.get(`${collection(project)}?${query}`);
  }

  get(project: string, number: string): Promise<WorkItem> {
    return this.api.get(`${collection(project)}/${encodeURIComponent(number)}`);
  }

  byId(id: string): Promise<WorkItem> {
    return this.api.get(item(id));
  }

  create(project: string, body: NewWorkItem): Promise<WorkItem> {
    return this.api.send('POST', collection(project), body);
  }

  update(id: string, changes: WorkItemChanges): Promise<WorkItem> {
    return this.api.send('PATCH', item(id), changes);
  }

  status(id: string, status: Status, reason?: string): Promise<WorkItem> {
    return this.api.send('PUT', item(id) + '/status', { status, blocked_reason: reason });
  }

  assign(id: string, principal: string): Promise<WorkItem> {
    const path = item(id) + '/assignee';
    return principal
      ? this.api.send('PUT', path, { assignee_principal_id: principal })
      : this.api.send('DELETE', path);
  }

  archive(id: string, archive: boolean): Promise<WorkItem> {
    return this.api.send('POST', item(id) + (archive ? '/archive' : '/restore'));
  }

  add(id: string, description: string): Promise<WorkItem> {
    return this.api.send('POST', item(id) + '/criteria', { description });
  }

  edit(id: string, cid: string, description: string): Promise<WorkItem> {
    return this.api.send('PUT', criterion(id, cid), { description });
  }

  move(id: string, cid: string, position: number): Promise<WorkItem> {
    return this.api.send('PUT', criterion(id, cid) + '/position', { position });
  }

  remove(id: string, cid: string): Promise<WorkItem> {
    return this.api.send('DELETE', criterion(id, cid));
  }

  meet(id: string, cid: string, kind: EvidenceKind, reference: string): Promise<WorkItem> {
    return this.api.send('PUT', criterion(id, cid) + '/met', { kind, reference });
  }

  unmet(id: string, cid: string): Promise<WorkItem> {
    return this.api.send('DELETE', criterion(id, cid) + '/met');
  }
}

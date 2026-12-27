import { computed, inject, Injectable, resource, Signal } from '@angular/core';
import { AgentsApi } from '../api/agents-api';
import { PermissionsApi } from '../api/permissions-api';
import { TeamsApi } from '../api/teams-api';
import { ProjectsApi } from '../delivery/projects-api';
import { Status, WorkItem } from './work-items-api';

export const statuses: Record<Status, string> = {
  open: 'Open',
  ready: 'Ready',
  in_progress: 'In progress',
  in_review: 'In review',
  blocked: 'Blocked',
  done: 'Done',
  cancelled: 'Cancelled',
};
export const statusKeys = Object.keys(statuses) as Status[];
export const kinds: Record<WorkItem['kind'], string> = {
  task: 'Task',
  bug: 'Bug',
  feature: 'Feature',
  chore: 'Chore',
  incident: 'Incident',
};
export const priorities: Record<WorkItem['priority'], string> = {
  none: 'None',
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  urgent: 'Urgent',
};

export function workProject(id: Signal<string>) {
  const projects = inject(ProjectsApi);
  const permissions = inject(PermissionsApi);
  return resource({
    params: id,
    loader: async ({ params }) => {
      const [project, grants] = await Promise.all([
        projects.project(params),
        permissions
          .granted(params, ['work_item.create', 'work_item.manage', 'session.create'])
          .catch(() => null),
      ]);
      return {
        project,
        grants,
        create: !project.archived_at && grants?.has('work_item.create'),
        manage: !project.archived_at && grants?.has('work_item.manage'),
        startSessions: !project.archived_at && !!grants?.has('session.create'),
      };
    },
  });
}

// Keep the directory scoped to one page. A missing directory permission must
// still let a reader open a Work Item and see its IDs.
@Injectable()
export class WorkItemDirectory {
  private readonly teamApi = inject(TeamsApi);
  private readonly agentApi = inject(AgentsApi);
  private readonly data = resource({
    loader: async () => {
      const [teams, people, agents] = await Promise.all([
        this.teamApi.list(true).catch(() => null),
        this.teamApi.people().catch(() => null),
        this.agentApi.list(true).catch(() => null),
      ]);
      const assignees = [
        ...(people ?? []).map((p) => ({
          id: p.id,
          name: p.display_name || p.email,
          active: p.status === 'active',
          agent: false,
        })),
        ...(agents ?? []).map((p) => ({
          id: p.id,
          name: p.display_name,
          active: p.status === 'active',
          agent: true,
        })),
      ];
      return { teams: teams ?? [], assignees, partial: !teams || !people || !agents };
    },
  });
  readonly teams = computed(() => this.data.value()?.teams ?? []);
  readonly assignees = computed(() => this.data.value()?.assignees ?? []);
  readonly partial = computed(() => this.data.value()?.partial);
  readonly teamNames = computed(() => new Map(this.teams().map((t) => [t.id, t.display_name])));
  readonly byId = computed(() => new Map(this.assignees().map((p) => [p.id, p])));
  name(id: string | null): string {
    return id ? (this.byId().get(id)?.name ?? id) : 'Unassigned';
  }
}

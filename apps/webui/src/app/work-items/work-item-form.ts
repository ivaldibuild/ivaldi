import { Component, computed, inject, input, linkedSignal, output } from '@angular/core';
import { form, FormField, maxLength, required } from '@angular/forms/signals';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { Project } from '../api/models';
import { RequestStatus } from '../shared/request-status';
import { kinds, priorities, WorkItemDirectory } from './work-item-context';
import { WorkItem, WorkItemChanges, WorkItemsApi } from './work-items-api';

@Component({
  selector: 'app-work-item-form',
  imports: [FormField, HlmButtonImports],
  templateUrl: './work-item-form.html',
  styleUrl: './fields.css',
})
export class WorkItemForm {
  private readonly api = inject(WorkItemsApi);
  protected readonly names = inject(WorkItemDirectory);
  readonly project = input.required<Project>();
  readonly item = input<WorkItem>();
  readonly saved = output<WorkItem>();
  readonly cancelled = output();
  protected readonly status = new RequestStatus();
  protected readonly kinds = Object.entries(kinds);
  protected readonly priorities = Object.entries(priorities);

  private readonly draft = linkedSignal(() => {
    const w = this.item();
    return {
      title: w?.title ?? '',
      description: w?.description ?? '',
      kind: w?.kind ?? 'task',
      priority: w?.priority ?? 'none',
      owner: w?.owner_team_id ?? this.project().owner_team_id,
      assignee: '',
      labels: w?.labels.join(', ') ?? '',
      criteria: '',
    };
  });
  protected readonly fields = form(this.draft, (path) => {
    required(path.title);
    maxLength(path.title, 512);
  });
  protected readonly valid = computed(() => this.fields().valid() && !!this.draft().title.trim());
  protected async save(event: Event) {
    event.preventDefault();
    if (!this.valid() || this.status.saving()) return;
    const d = this.draft();
    const w = this.item();
    const title = d.title.trim();
    const labels = d.labels
      .split(',')
      .map((l) => l.trim())
      .filter(Boolean);
    await this.status.run(async () => {
      if (!w) {
        this.saved.emit(
          await this.api.create(this.project().id, {
            title,
            description: d.description,
            kind: d.kind,
            priority: d.priority,
            labels,
            owner_team_id: d.owner,
            assignee_principal_id: d.assignee || undefined,
            acceptance_criteria: d.criteria
              .split('\n')
              .map((c) => c.trim())
              .filter(Boolean),
          }),
        );
        return;
      }
      const changes: WorkItemChanges = {};
      if (title !== w.title) changes.title = title;
      if (d.description !== w.description) changes.description = d.description;
      if (d.kind !== w.kind) changes.kind = d.kind;
      if (d.priority !== w.priority) changes.priority = d.priority;
      if (d.owner !== w.owner_team_id) changes.owner_team_id = d.owner;
      if (d.labels !== w.labels.join(', ')) changes.labels = labels;
      this.saved.emit(Object.keys(changes).length ? await this.api.update(w.id, changes) : w);
    });
  }
}

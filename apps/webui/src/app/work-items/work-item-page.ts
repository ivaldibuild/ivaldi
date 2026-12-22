import { Component, computed, inject, input, linkedSignal, resource } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import {
  lucideArchive,
  lucidePencil,
  lucideUndo2,
  lucideBot,
  lucideUserRound,
} from '@ng-icons/lucide';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { Copyable } from '../shared/copyable';
import { formatDayAndTime } from '../shared/dates';
import { RequestStatus } from '../shared/request-status';
import { WorkItem, WorkItemsApi, Criterion } from './work-items-api';
import { WorkItemDirectory, workProject, kinds, priorities } from './work-item-context';
import { Action, WorkItemDialog } from './work-item-dialog';
import { WorkItemForm } from './work-item-form';
import { CriteriaList } from './criteria-list';
import { WorkStatus } from './work-status';

@Component({
  selector: 'app-work-item-page',
  templateUrl: './work-item-page.html',
  imports: [
    RouterLink,
    NgIcon,
    HlmButtonImports,
    Copyable,
    CriteriaList,
    WorkItemDialog,
    WorkItemForm,
    WorkStatus,
  ],
  providers: [
    WorkItemDirectory,
    provideIcons({
      lucideArchive,
      lucidePencil,
      lucideUndo2,
      lucideBot,
      lucideUserRound,
    }),
  ],
})
export class WorkItemPage {
  readonly projectId = input.required<string>();
  readonly number = input.required<string>();
  private readonly api = inject(WorkItemsApi);
  private readonly router = inject(Router);
  protected readonly directory = inject(WorkItemDirectory);
  protected readonly context = workProject(this.projectId);
  protected readonly kinds = kinds;
  protected readonly priorities = priorities;
  protected readonly formatTime = formatDayAndTime;
  protected readonly listUrl = computed(() => ['/projects', this.projectId(), 'work-items']);
  protected readonly creating = computed(() => this.number() === 'new');
  protected readonly item = resource({
    params: () => (this.creating() ? undefined : { id: this.projectId(), number: this.number() }),
    loader: ({ params }) => this.api.get(params.id, params.number),
  });
  protected readonly editable = computed(
    () =>
      this.context.hasValue() &&
      this.context.value().manage &&
      this.item.hasValue() &&
      !this.item.value().archived_at,
  );
  protected readonly editing = linkedSignal({
    source: () => this.projectId() + '/' + this.number(),
    computation: () => false,
  });
  protected readonly action = linkedSignal<string, Action | null>({
    source: () => this.projectId() + '/' + this.number(),
    computation: () => null,
  });
  protected readonly moving = new RequestStatus();

  protected cancel() {
    if (this.creating())
      void this.router.navigate(this.listUrl(), { queryParamsHandling: 'preserve' });
    else this.editing.set(false);
  }
  protected saved(w: WorkItem) {
    if (this.creating()) {
      void this.router.navigate([...this.listUrl(), w.number], {
        replaceUrl: true,
        queryParamsHandling: 'preserve',
      });
    } else if (this.item.hasValue() && this.item.value().id === w.id) {
      this.item.set(w);
      this.editing.set(false);
      this.action.set(null);
      this.moving.error.set(null);
    }
  }
  protected async move(w: WorkItem, c: Criterion, delta: number) {
    if (this.moving.saving()) return;
    await this.moving.run(async () =>
      this.saved(await this.api.move(w.id, c.id, c.position + delta)),
    );
  }
  protected retry() {
    this.context.reload();
    this.item.reload();
  }
}

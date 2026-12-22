import {
  AfterViewInit,
  Component,
  computed,
  ElementRef,
  inject,
  input,
  linkedSignal,
  output,
  viewChild,
} from '@angular/core';
import { form, FormField } from '@angular/forms/signals';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { RequestStatus } from '../shared/request-status';
import { statuses, statusKeys, WorkItemDirectory } from './work-item-context';
import { Criterion, EvidenceKind, WorkItem, WorkItemsApi } from './work-items-api';

export type Action =
  | { kind: 'status' | 'assign' | 'archive' | 'restore' | 'add' }
  | { kind: 'edit' | 'remove' | 'meet' | 'unmet'; criterion: Criterion };

const titles = {
  status: 'Change status',
  assign: 'Assign Work Item',
  archive: 'Archive Work Item',
  restore: 'Restore Work Item',
  add: 'Add criterion',
  edit: 'Edit criterion',
  remove: 'Remove criterion',
  meet: 'Mark criterion met',
  unmet: 'Mark criterion unmet',
};

@Component({
  selector: 'app-work-item-dialog',
  imports: [FormField, HlmButtonImports],
  templateUrl: './work-item-dialog.html',
  styleUrl: './fields.css',
  styles: [
    `
      dialog::backdrop {
        background: var(--overlay);
      }
    `,
  ],
})
export class WorkItemDialog implements AfterViewInit {
  private readonly dialog = viewChild.required<ElementRef<HTMLDialogElement>>('dialog');
  private readonly api = inject(WorkItemsApi);
  protected readonly names = inject(WorkItemDirectory);
  protected readonly request = new RequestStatus();
  readonly item = input.required<WorkItem>();
  readonly action = input.required<Action>();
  readonly saved = output<WorkItem>();
  readonly cancelled = output();
  protected readonly statuses = statuses;
  protected readonly statusKeys = statusKeys;
  protected readonly title = computed(() => titles[this.action().kind]);
  protected readonly criterion = computed(() => {
    const action = this.action();
    return 'criterion' in action ? action.criterion : null;
  });
  private readonly draft = linkedSignal(() => ({
    status: this.item().status,
    reason: this.item().blocked_reason ?? '',
    assignee: this.item().assignee_principal_id ?? '',
    description: this.criterion()?.description ?? '',
    kind: 'note' as EvidenceKind,
    reference: '',
  }));
  protected readonly fields = form(this.draft);
  protected readonly valid = computed(() => {
    const d = this.draft();
    switch (this.action().kind) {
      case 'status':
        return d.status !== 'blocked' || !!d.reason.trim();
      case 'assign':
        return d.assignee !== (this.item().assignee_principal_id ?? '');
      case 'add':
      case 'edit':
        return !!d.description.trim() && d.description.trim() !== this.criterion()?.description;
      case 'meet':
        return !!d.reference.trim();
      default:
        return true;
    }
  });

  ngAfterViewInit() {
    this.dialog().nativeElement.showModal();
  }

  protected cancel(event: Event) {
    event.preventDefault();
    if (!this.request.saving()) {
      this.dialog().nativeElement.close();
      this.cancelled.emit();
    }
  }

  protected async submit(event: Event) {
    event.preventDefault();
    if (!this.valid() || this.request.saving()) return;
    await this.request.run(async () => {
      const updated = await this.apply(this.item().id, this.action());
      this.dialog().nativeElement.close();
      this.saved.emit(updated);
    });
  }

  private apply(id: string, action: Action): Promise<WorkItem> {
    const d = this.draft();
    switch (action.kind) {
      case 'status':
        return this.api.status(id, d.status, d.status === 'blocked' ? d.reason.trim() : undefined);
      case 'assign':
        return this.api.assign(id, d.assignee);
      case 'archive':
      case 'restore':
        return this.api.archive(id, action.kind === 'archive');
      case 'add':
        return this.api.add(id, d.description.trim());
      case 'edit':
        return this.api.edit(id, action.criterion.id, d.description.trim());
      case 'remove':
        return this.api.remove(id, action.criterion.id);
      case 'meet':
        return this.api.meet(id, action.criterion.id, d.kind, d.reference.trim());
      case 'unmet':
        return this.api.unmet(id, action.criterion.id);
    }
  }
}

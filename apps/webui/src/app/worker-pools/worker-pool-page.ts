import {
  Component,
  computed,
  effect,
  inject,
  input,
  linkedSignal,
  resource,
  signal,
} from '@angular/core';
import { form, FormField, maxLength, required, submit } from '@angular/forms/signals';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideArchive, lucidePencil, lucidePlus, lucideUndo2 } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmBadgeImports } from '@spartan-ng/helm/badge';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../api/api-client';
import { CurrentUser } from '../api/current-user';
import { PageHeader } from '../delivery/page-header';
import { OutboundLabel } from '../sessions/outbound-label';
import { ConfirmDialog } from '../shared/confirm-dialog';
import { DayAndTimePipe } from '../shared/dates';
import { latest } from '../shared/latest';
import { RequestStatus } from '../shared/request-status';
import { AddWorker } from './add-worker';
import { keyStatus } from './key-status';
import { PoolKeys } from './pool-keys';
import { Worker, WorkerPoolsApi } from './worker-pools-api';

/** How often the workers are read again, faster while one is expected. */
const refreshMs = 10_000;
const expectingMs = 3000;

/** One Worker Pool: the workers in it, whether each is there, and how to add another. */
@Component({
  selector: 'app-worker-pool-page',
  imports: [
    FormField,
    NgIcon,
    AddWorker,
    ConfirmDialog,
    DayAndTimePipe,
    HlmAlertImports,
    HlmBadgeImports,
    HlmButtonImports,
    HlmFieldImports,
    HlmInputImports,
    HlmSpinnerImports,
    OutboundLabel,
    PageHeader,
    PoolKeys,
  ],
  providers: [provideIcons({ lucideArchive, lucidePencil, lucidePlus, lucideUndo2 })],
  templateUrl: './worker-pool-page.html',
})
export class WorkerPoolPage {
  private readonly api = inject(WorkerPoolsApi);

  /** The `:id` route parameter. */
  readonly id = input.required<string>();

  protected readonly canManage = inject(CurrentUser).canManageOrganization;
  protected readonly data = resource({
    params: () => this.id(),
    loader: ({ params }) => this.api.get(params),
  });
  protected readonly pool = computed(() => (this.data.hasValue() ? this.data.value() : null));
  protected readonly failure = computed(() => {
    const error = this.data.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });
  private readonly workersData = resource({
    params: () => this.id(),
    loader: ({ params }) => this.api.workers(params),
  });
  protected readonly workersRead = latest(this.workersData, this.id);
  protected readonly workersFailed = computed(() => !!this.workersData.error());
  /** Connected workers first, then the ones seen last. */
  protected readonly workers = computed(() =>
    [...(this.workersRead() ?? [])].sort(
      (a, b) =>
        Number(b.online) - Number(a.online) ||
        (b.last_report_at ?? '').localeCompare(a.last_report_at ?? ''),
    ),
  );

  protected readonly keysData = resource({
    params: () => this.id(),
    loader: ({ params }) => this.api.keys(params),
  });
  protected readonly keys = latest(this.keysData, this.id);
  /** Whether a worker is about to say if it could read a key, such as one just set. */
  private readonly expecting = computed(() => {
    const list = this.keys();
    return (
      !!list &&
      list.keys.some((key) => keyStatus(key, list, this.workersRead() ?? []).state === 'waiting')
    );
  });

  protected readonly adding = linkedSignal({ source: this.id, computation: () => false });
  protected readonly confirmingArchive = signal(false);
  protected readonly request = new RequestStatus();
  protected readonly archive = async () => {
    this.data.set(await this.api.archive(this.id(), true));
    this.adding.set(false);
  };

  protected readonly renaming = linkedSignal({ source: this.id, computation: () => false });
  private readonly model = linkedSignal(() => ({ name: this.pool()?.display_name ?? '' }));
  protected readonly fields = form(this.model, (path) => {
    required(path.name, { message: 'Give the pool a name.' });
    maxLength(path.name, 255, { message: 'Use at most 255 characters.' });
  });

  constructor() {
    effect((onCleanup) => {
      // The keys too: someone else may change them.
      const timer = setInterval(
        () => this.reload(),
        this.adding() || this.expecting() ? expectingMs : refreshMs,
      );
      onCleanup(() => clearInterval(timer));
    });
  }

  protected reload(): void {
    this.keysData.reload();
    this.workersData.reload();
  }

  protected missingSandboxKey(worker: Worker): boolean {
    return !!worker.pool_keys?.keys.some((k) => k.purpose === 'sandbox_provider' && !k.ready);
  }

  /** The keys the worker reads from files on its machine, which win over the pool's. */
  protected keyFiles(worker: Worker): string | null {
    const files = (worker.pool_keys?.keys ?? []).filter((k) => k.source === 'file');
    return files.map((k) => k.name || 'sandbox provider').join(', ') || null;
  }

  protected async restore(): Promise<void> {
    await this.request.run(async () => this.data.set(await this.api.archive(this.id(), false)));
  }

  protected async rename(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.fields, async () => {
      const name = this.model().name.trim();
      if (
        await this.request.run(async () => this.data.set(await this.api.rename(this.id(), name)))
      ) {
        this.renaming.set(false);
      }
      return undefined;
    });
  }
}

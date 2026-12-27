import { Component, computed, DOCUMENT, inject, input, output, signal } from '@angular/core';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideCircleCheck } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { CodeBlock } from '../shared/code-block';
import { DayAndTimePipe } from '../shared/dates';
import { RequestStatus } from '../shared/request-status';
import { modelServices, workerCommands, workerConfig } from './worker-config';
import {
  IssuedWorkerEnrolment,
  PoolKey,
  Worker,
  WorkerPool,
  WorkerPoolsApi,
} from './worker-pools-api';

/**
 * Adds a worker to a pool: its configuration, the commands that start it, and its enrolment
 * token, then the wait until it reports. The pool's page reads the workers.
 */
@Component({
  selector: 'app-add-worker',
  imports: [
    CodeBlock,
    DayAndTimePipe,
    NgIcon,
    HlmAlertImports,
    HlmButtonImports,
    HlmFieldImports,
    HlmSpinnerImports,
  ],
  providers: [provideIcons({ lucideCircleCheck })],
  templateUrl: './add-worker.html',
})
export class AddWorker {
  private readonly api = inject(WorkerPoolsApi);

  readonly pool = input.required<WorkerPool>();
  /** The pool's keys, which the worker reads itself. */
  readonly keys = input<PoolKey[]>([]);
  readonly workers = input.required<Worker[]>();
  readonly closed = output();

  protected readonly modelServices = modelServices;
  protected readonly modelService = signal(modelServices[0].name);
  private readonly choices = computed(() => ({
    // The control plane serves this page, so its address is the page's own.
    controlPlaneUrl: this.origin,
    provider: this.pool().sandbox_provider,
    modelService: this.modelService(),
    poolKeys: this.keys(),
  }));
  private readonly origin = inject(DOCUMENT).location.origin;
  protected readonly config = computed(() => workerConfig(this.choices()));
  protected readonly commands = computed(() => workerCommands(this.choices()));

  protected readonly hasModelKey = computed(() => this.keys().some((k) => k.purpose === 'model'));
  /** Whether the pool has every key a worker needs, so that none is typed on its machine. */
  protected readonly hasKeys = computed(
    () => this.hasModelKey() && this.keys().some((k) => k.purpose === 'sandbox_provider'),
  );

  protected readonly request = new RequestStatus();
  protected readonly enrolment = signal<IssuedWorkerEnrolment | null>(null);
  /** The workers there were when the token was made, to tell the new one from them. */
  private readonly before = signal<ReadonlySet<string>>(new Set());
  protected readonly connected = computed(() =>
    this.enrolment()
      ? (this.workers().find((w) => !this.before().has(w.id) && w.online) ?? null)
      : null,
  );

  protected pickModel(event: Event): void {
    this.modelService.set((event.target as HTMLSelectElement).value);
  }

  protected async createToken(): Promise<void> {
    await this.request.run(async () => {
      const [workers, enrolment] = await Promise.all([
        this.api.workers(this.pool().id),
        this.api.enrol(this.pool().id),
      ]);
      this.before.set(new Set(workers.map((w) => w.id)));
      this.enrolment.set(enrolment);
    });
  }
}

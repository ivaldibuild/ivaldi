import { Component, computed, inject, resource, signal } from '@angular/core';
import { form, FormField, maxLength, required, submit } from '@angular/forms/signals';
import { Router, RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideCpu, lucidePlus } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmBadgeImports } from '@spartan-ng/helm/badge';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../api/api-client';
import { CurrentUser } from '../api/current-user';
import { PageHeader } from '../delivery/page-header';
import { RequestStatus } from '../shared/request-status';
import { providers } from './worker-config';
import { WorkerPool, WorkerPoolsApi } from './worker-pools-api';

const emptyPool = { name: '', provider: providers[0].value };

/** The Organisation's Worker Pools: who runs Agents' Sessions, and whether anyone is there to. */
@Component({
  selector: 'app-worker-pools-page',
  imports: [
    FormField,
    NgIcon,
    RouterLink,
    HlmAlertImports,
    HlmBadgeImports,
    HlmButtonImports,
    HlmFieldImports,
    HlmInputImports,
    HlmSpinnerImports,
    PageHeader,
  ],
  providers: [provideIcons({ lucideCpu, lucidePlus })],
  templateUrl: './worker-pools-page.html',
})
export class WorkerPoolsPage {
  private readonly api = inject(WorkerPoolsApi);
  private readonly router = inject(Router);

  /** Pools are managed with worker_pool.manage, which owners and admins hold. */
  protected readonly canManage = inject(CurrentUser).canManageOrganization;
  protected readonly showArchived = signal(false);
  protected readonly data = resource({
    params: () => ({ archived: this.showArchived() }),
    loader: async ({ params }) => {
      const pools = await this.api.list(params.archived);
      return Promise.all(
        pools.map(async (pool) => ({
          pool,
          workers: await this.api.workers(pool.id).catch(() => null),
        })),
      );
    },
  });
  protected readonly rows = computed(() =>
    (this.data.hasValue() ? this.data.value() : []).map(({ pool, workers }) => {
      const online = workers?.filter((w) => w.online).length ?? 0;
      return {
        ...pool,
        workers: !workers
          ? 'Its workers couldn’t be read'
          : workers.length === 0
            ? 'No workers yet'
            : `${online} of ${workers.length} ${workers.length === 1 ? 'worker' : 'workers'} connected`,
      };
    }),
  );
  protected readonly failure = computed(() => {
    const error = this.data.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  protected readonly providers = providers;
  protected readonly creating = signal(false);
  protected readonly request = new RequestStatus();
  private readonly model = signal({ ...emptyPool });
  protected readonly fields = form(this.model, (path) => {
    required(path.name, { message: 'Name the pool, such as Main.' });
    maxLength(path.name, 255, { message: 'Use at most 255 characters.' });
  });
  protected readonly provider = computed(() =>
    providers.find((p) => p.value === this.model().provider),
  );

  protected cancel(): void {
    this.creating.set(false);
    this.request.error.set(null);
    this.fields().reset({ ...emptyPool });
  }

  protected async create(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.fields, async () => {
      const { name, provider } = this.model();
      let created: WorkerPool | undefined;
      await this.request.run(async () => {
        created = await this.api.create(name.trim(), provider);
      });
      if (created) {
        // Its page is where the first worker is added.
        await this.router.navigate(['/worker-pools', created.id]);
      }
      return undefined;
    });
  }
}

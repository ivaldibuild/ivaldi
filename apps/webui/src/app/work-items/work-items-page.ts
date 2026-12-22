import { Component, computed, inject, input, resource } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import {
  lucidePlus,
  lucideListChecks,
  lucideChevronLeft,
  lucideChevronRight,
  lucideBot,
  lucideUserRound,
  lucideFlag,
} from '@ng-icons/lucide';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { PageHeader } from '../delivery/page-header';
import { Filters, WorkItemsApi } from './work-items-api';
import {
  WorkItemDirectory,
  workProject,
  statusKeys,
  statuses,
  kinds,
  priorities,
} from './work-item-context';
import { WorkStatus } from './work-status';

@Component({
  selector: 'app-work-items-page',
  templateUrl: './work-items-page.html',
  styleUrl: './work-items-page.css',
  imports: [RouterLink, PageHeader, NgIcon, HlmButtonImports, WorkStatus],
  providers: [
    WorkItemDirectory,
    provideIcons({
      lucidePlus,
      lucideListChecks,
      lucideChevronLeft,
      lucideChevronRight,
      lucideBot,
      lucideUserRound,
      lucideFlag,
    }),
  ],
})
export class WorkItemsPage {
  readonly projectId = input.required<string>();
  private readonly api = inject(WorkItemsApi);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  protected readonly directory = inject(WorkItemDirectory);
  protected readonly context = workProject(this.projectId);
  protected readonly statuses = statuses;
  protected readonly statusKeys = statusKeys;
  protected readonly kinds = kinds;
  protected readonly priorities = priorities;
  private readonly query = toSignal(this.route.queryParamMap, {
    initialValue: this.route.snapshot.queryParamMap,
  });
  protected readonly filters = computed<Filters>(() => {
    const q = this.query();
    return {
      status: q.get('status') ?? '',
      team: q.get('team') ?? '',
      assignee: q.get('assignee') ?? '',
      archived: q.get('archived') === 'true',
      next: q.get('next') ?? '',
      previous: q.get('previous') ?? '',
    };
  });
  protected readonly filtered = computed(() => {
    const f = this.filters();
    return !!(f.status || f.team || f.assignee || f.archived);
  });
  protected readonly items = resource({
    params: () => ({ project: this.projectId(), filters: this.filters() }),
    loader: ({ params }) => this.api.list(params.project, params.filters),
  });
  protected readonly rows = computed(() =>
    this.items.hasValue()
      ? this.items.value().items.map((item) => {
          const person = this.directory.byId().get(item.assignee_principal_id ?? '');
          return {
            item,
            initials: person?.name
              .split(/\s+/)
              .slice(0, 2)
              .map((s) => s.charAt(0))
              .join('')
              .toUpperCase(),
            agent: person?.agent,
            met: item.acceptance_criteria.filter((c) => c.met).length,
            total: item.acceptance_criteria.length,
          };
        })
      : [],
  );
  protected change(changes: Partial<Filters>) {
    const f = { ...this.filters(), next: '', previous: '', ...changes };
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: Object.fromEntries(Object.entries(f).filter(([, v]) => v)),
    });
  }
  protected retry() {
    this.context.reload();
    this.items.reload();
  }
}

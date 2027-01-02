import { Component, computed, effect, inject, input, linkedSignal, resource } from '@angular/core';
import { form, FormField, maxLength } from '@angular/forms/signals';
import { Router, RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideBot, lucideCircleAlert, lucidePlay } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmBadgeImports } from '@spartan-ng/helm/badge';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../api/api-client';
import { PermissionsApi } from '../api/permissions-api';
import { SourcesApi } from '../api/sources-api';
import { PageHeader } from '../delivery/page-header';
import { ProjectsApi } from '../delivery/projects-api';
import { latest } from '../shared/latest';
import { RequestStatus } from '../shared/request-status';
import { WorkItemsApi } from '../work-items/work-items-api';
import { OutboundLabel } from './outbound-label';
import { agentProblem, defaultPool, poolProblem } from './readiness';
import { harnessLabel, limitWords, toolLabels } from './run-config';
import { shortDuration } from './session-words';
import { Session, SessionsApi } from './sessions-api';

const modes: { mode: Session['mode']; label: string; detail: string }[] = [
  {
    mode: 'direct',
    label: 'Work straight away',
    detail: 'It starts at once. You can still steer it while it works.',
  },
  {
    mode: 'plan_first',
    label: 'Show me a plan first',
    detail:
      'It reads the code and writes a plan, then waits up to 24 hours for you to approve it or ask for changes.',
  },
];

/** How often the page looks again while something a Session needs is missing. */
const refreshMs = 5000;

/**
 * Starts a Session on a Work Item: which Agent, with what instructions, in which repositories.
 * It says what the Session will run in, and what is missing before one can start.
 */
@Component({
  selector: 'app-start-session-page',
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
    OutboundLabel,
    PageHeader,
  ],
  providers: [provideIcons({ lucideBot, lucideCircleAlert, lucidePlay })],
  templateUrl: './start-session-page.html',
})
export class StartSessionPage {
  private readonly api = inject(SessionsApi);
  private readonly projects = inject(ProjectsApi);
  private readonly workItems = inject(WorkItemsApi);
  private readonly sourcesApi = inject(SourcesApi);
  private readonly permissions = inject(PermissionsApi);
  private readonly router = inject(Router);

  readonly projectId = input.required<string>();
  readonly number = input.required<string>();
  /** The Session to start again like, from the query. */
  readonly from = input<string>();

  protected readonly data = resource({
    params: () => ({ projectId: this.projectId(), number: this.number(), from: this.from() }),
    loader: async ({ params }) => {
      const [project, item, sources, granted] = await Promise.all([
        this.projects.project(params.projectId),
        this.workItems.get(params.projectId, params.number),
        this.sourcesApi.list(params.projectId).catch(() => []),
        this.permissions.granted(params.projectId, ['session.create']),
      ]);
      // What the last Session used is the best guess for the next one.
      const previous = await (
        params.from
          ? this.api.get(params.from)
          : this.api.forWorkItem(item.id).then((page) => page.items[0] ?? null)
      ).catch(() => null);
      return { project, item, sources, previous, allowed: granted.has('session.create') };
    },
  });
  protected readonly loaded = computed(() => (this.data.hasValue() ? this.data.value() : null));

  protected readonly setupData = resource({
    params: () => this.projectId(),
    loader: ({ params }) => this.api.setup(params),
  });
  protected readonly setup = latest(this.setupData, this.projectId);
  protected readonly failure = computed(() => {
    const error = this.data.error() ?? (this.setup() ? undefined : this.setupData.error());
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  private readonly draft = linkedSignal(() => {
    const again = this.from() ? this.loaded()?.previous : null;
    return { instructions: again?.instructions ?? '', baseRef: again?.base_ref ?? '' };
  });
  protected readonly fields = form(this.draft, (path) => {
    maxLength(path.instructions, 16384, { message: 'Use at most 16,384 characters.' });
    maxLength(path.baseRef, 255, { message: 'Use at most 255 characters.' });
  });

  /** The pool picked by hand; the Project's own until then. */
  private readonly pickedPool = linkedSignal<string, string | null>({
    source: this.projectId,
    computation: () => null,
  });
  protected readonly pool = computed(() => {
    const setup = this.setup();
    if (!setup) {
      return null;
    }
    return setup.worker_pools.find((p) => p.id === this.pickedPool()) ?? defaultPool(setup);
  });

  /** Every Agent, those that can work here first. */
  protected readonly agents = computed(() =>
    (this.setup()?.agents ?? [])
      .map((agent) => ({ ...agent, problem: agentProblem(agent, this.pool(), this.mode()) }))
      .sort((a, b) => Number(!!a.problem) - Number(!!b.problem)),
  );
  private readonly pickedAgent = linkedSignal<string, string | null>({
    source: () => `${this.projectId()}/${this.number()}`,
    computation: () => null,
  });
  /**
   * The Agent picked, else the one used last, else the assignee, else the Project's default, else
   * the only one ready. The default never stands in for an assigned Agent that isn't ready.
   */
  protected readonly agentId = computed(() => {
    const ready = this.agents().filter((a) => !a.problem);
    const assignee = this.loaded()?.item.assignee_principal_id;
    const wanted = [
      this.pickedAgent(),
      this.loaded()?.previous?.agent_id,
      assignee,
      this.agents().some((a) => a.id === assignee) ? null : this.setup()?.default_agent.agent_id,
    ];
    return (
      wanted.find((id) => ready.some((a) => a.id === id)) ??
      (ready.length === 1 ? ready[0].id : null)
    );
  });
  protected readonly agent = computed(
    () => this.agents().find((a) => a.id === this.agentId()) ?? null,
  );
  protected readonly harnessLabel = harnessLabel;
  protected readonly limitWords = limitWords;
  protected readonly toolLabels = toolLabels;

  protected readonly sources = computed(() =>
    (this.loaded()?.sources ?? []).filter((s) => !s.archived_at),
  );
  protected readonly sourceIds = linkedSignal<string[]>(() => {
    const sources = this.sources();
    const previous = this.loaded()?.previous;
    if (previous) {
      return previous.sources.filter((id) => sources.some((s) => s.id === id));
    }
    return sources.length === 1 ? [sources[0].id] : [];
  });

  protected readonly modes = modes;
  protected readonly mode = linkedSignal<Session['mode']>(
    () => this.loaded()?.previous?.mode ?? 'direct',
  );

  /** What must be put right before a Session can start here, with where to do it. */
  protected readonly missing = computed(() => {
    const setup = this.setup();
    if (!setup) {
      return [];
    }
    const setupLink = ['/projects', this.projectId(), 'session-setup'];
    const problems: { text: string; action: string; link: string[] }[] = [];
    if (!setup.sandbox_profile) {
      problems.push({
        text: 'This Project has no default Sandbox Profile, which says what a Session’s sandbox starts from.',
        action: 'Set one up',
        link: setupLink,
      });
    }
    const pool = this.pool();
    if (!pool) {
      problems.push({
        text: 'No Worker Pool runs this Project’s Sessions.',
        action: 'Choose one',
        link: setupLink,
      });
    } else {
      const problem = poolProblem(pool);
      if (problem) {
        problems.push({
          text: problem,
          action: 'See the Worker Pool',
          link: ['/worker-pools', pool.id],
        });
      }
    }
    if (setup.agents.length === 0) {
      problems.push({
        text: 'Your Organisation has no Agents yet.',
        action: 'Create one',
        link: ['/settings', 'agents'],
      });
    } else if (!this.agents().some((a) => !a.problem)) {
      problems.push({
        text: 'No Agent is ready to work in this Project.',
        action: 'See what each one needs',
        link: setupLink,
      });
    }
    return problems;
  });
  protected readonly closed = computed(() => {
    const item = this.loaded()?.item;
    return !!item && (!!item.archived_at || item.status === 'done' || item.status === 'cancelled');
  });
  protected readonly canStart = computed(
    () => !!this.agentId() && this.missing().length === 0 && !this.request.saving(),
  );
  protected readonly duration = computed(() =>
    shortDuration(this.setup()?.sandbox_profile?.max_duration ?? ''),
  );
  protected readonly request = new RequestStatus();

  constructor() {
    effect((onCleanup) => {
      if (this.missing().length === 0) {
        return;
      }
      const timer = setInterval(() => this.setupData.reload(), refreshMs);
      onCleanup(() => clearInterval(timer));
    });
  }

  protected pickAgent(id: string): void {
    this.pickedAgent.set(id);
  }

  protected pickPool(event: Event): void {
    this.pickedPool.set((event.target as HTMLSelectElement).value);
  }

  protected toggleSource(id: string, event: Event): void {
    const checked = (event.target as HTMLInputElement).checked;
    this.sourceIds.update((ids) => (checked ? [...ids, id] : ids.filter((other) => other !== id)));
  }

  protected async start(event: Event): Promise<void> {
    event.preventDefault();
    const agentId = this.agentId();
    const loaded = this.loaded();
    const pool = this.pool();
    if (!this.canStart() || !agentId || !loaded || !pool || this.fields().invalid()) {
      return;
    }
    let startedId = '';
    const done = await this.request.run(async () => {
      const session = await this.api.start(loaded.item.id, {
        agent_id: agentId,
        ...(this.agent()?.claude_subscription ? { claude_subscription: true } : {}),
        instructions: this.draft().instructions.trim(),
        mode: this.mode(),
        sources: this.sourceIds(),
        base_ref: this.sourceIds().length > 0 ? this.draft().baseRef.trim() : '',
        ...(pool.id === this.setup()?.worker_pool_id ? {} : { worker_pool_id: pool.id }),
      });
      startedId = session.id;
    });
    if (done) {
      await this.router.navigate(['/sessions', startedId]);
    } else {
      this.setupData.reload();
    }
  }
}

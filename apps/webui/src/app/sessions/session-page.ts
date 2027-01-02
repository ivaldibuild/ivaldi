import {
  afterNextRender,
  Component,
  computed,
  DOCUMENT,
  effect,
  inject,
  Injector,
  input,
  resource,
  signal,
  untracked,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import {
  lucideArrowDown,
  lucideCirclePause,
  lucideClipboardList,
  lucideGitMerge,
  lucideGitPullRequest,
  lucideGitPullRequestClosed,
  lucideRotateCcw,
  lucideSquare,
} from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../api/api-client';
import { ApprovalsApi } from '../api/approvals-api';
import { PermissionsApi } from '../api/permissions-api';
import { SourcesApi } from '../api/sources-api';
import { Session as SignIn } from '../auth/session';
import { ProjectsApi } from '../delivery/projects-api';
import { ConfirmDialog } from '../shared/confirm-dialog';
import { Copyable } from '../shared/copyable';
import { DayAndTimePipe, formatElapsed } from '../shared/dates';
import { latest } from '../shared/latest';
import { MarkdownText } from '../shared/markdown-text';
import { WorkItemsApi } from '../work-items/work-items-api';
import { OutboundLabel } from './outbound-label';
import { SessionEntry } from './session-entry';
import { FeedState, SessionEvent, SessionEvents } from './session-events';
import { SessionStatusLabel } from './session-status';
import {
  explainFailure,
  hasEnded,
  pullRequestIcons,
  pullRequestStatuses,
  statusLabel,
} from './session-words';
import { SessionsApi } from './sessions-api';
import { SteerBox } from './steer-box';
import { transcript } from './transcript';

/** How often a Session that no worker has taken yet looks at its pool again. */
const poolRefreshMs = 10_000;
/** How long after a failed refresh the Session is read again. */
const retryMs = 3000;
/** How close to the end of the page still counts as reading the latest activity. */
const nearEndPx = 120;

/**
 * One Session: what its Agent does as it happens, what a person told it, and what came of it. The
 * activity follows the event stream; the Session itself is read again when its status changes.
 */
@Component({
  selector: 'app-session-page',
  imports: [
    RouterLink,
    NgIcon,
    HlmAlertImports,
    HlmButtonImports,
    HlmSpinnerImports,
    ConfirmDialog,
    Copyable,
    DayAndTimePipe,
    MarkdownText,
    OutboundLabel,
    SessionEntry,
    SessionStatusLabel,
    SteerBox,
  ],
  providers: [
    provideIcons({
      lucideArrowDown,
      lucideCirclePause,
      lucideClipboardList,
      lucideGitMerge,
      lucideGitPullRequest,
      lucideGitPullRequestClosed,
      lucideRotateCcw,
      lucideSquare,
    }),
  ],
  host: { '(window:scroll)': 'scrolled()' },
  templateUrl: './session-page.html',
})
export class SessionPage {
  private readonly api = inject(SessionsApi);
  private readonly feed = inject(SessionEvents);
  private readonly signIn = inject(SignIn);
  private readonly projects = inject(ProjectsApi);
  private readonly workItems = inject(WorkItemsApi);
  private readonly sourcesApi = inject(SourcesApi);
  private readonly principals = inject(ApprovalsApi);
  private readonly permissions = inject(PermissionsApi);
  private readonly document = inject(DOCUMENT);
  private readonly injector = inject(Injector);

  /** The `:id` route parameter. */
  readonly id = input.required<string>();

  protected readonly data = resource({
    params: () => this.id(),
    loader: ({ params }) => this.api.get(params),
  });
  protected readonly session = latest(this.data, this.id);
  protected readonly failure = computed(() => {
    const error = this.session() ? undefined : this.data.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  private readonly projectId = computed(() => this.session()?.project_id);
  private readonly workItemId = computed(() => this.session()?.work_item_id);

  private readonly projectData = resource({
    params: () => this.projectId(),
    loader: async ({ params }) => {
      const [project, sources, granted] = await Promise.all([
        this.projects.project(params),
        this.sourcesApi.list(params, true).catch(() => []),
        this.permissions
          .granted(params, ['session.create', 'session.manage'])
          .catch(() => new Set<string>()),
      ]);
      return { project, sources, granted };
    },
  });
  protected readonly project = computed(() =>
    this.projectData.hasValue() ? this.projectData.value().project : null,
  );
  private readonly sources = computed(() =>
    this.projectData.hasValue() ? this.projectData.value().sources : [],
  );
  private readonly granted = computed(() =>
    this.projectData.hasValue() ? this.projectData.value().granted : new Set<string>(),
  );
  protected readonly sourceNames = computed(
    () => new Map(this.sources().map((s) => [s.id, s.full_name])),
  );

  private readonly workItemData = resource({
    params: () => this.workItemId(),
    loader: ({ params }) => this.workItems.byId(params),
  });
  protected readonly workItem = latest(this.workItemData, this.workItemId);
  /** Criteria this Session proposed as met, which a person has not looked at yet. */
  protected readonly proposed = computed(
    () =>
      this.workItem()?.acceptance_criteria.filter((c) => c.proposal?.session_id === this.id())
        .length ?? 0,
  );

  private readonly poolData = resource({
    params: () => (this.session() ? this.id() : undefined),
    loader: ({ params }) => this.api.pool(params),
  });
  protected readonly pool = latest(this.poolData, this.id);

  // The activity.
  private readonly events = signal<SessionEvent[]>([]);
  protected readonly feedState = signal<FeedState>('connecting');
  protected readonly activity = computed(() =>
    transcript(this.events(), this.session()?.continues),
  );

  /** Everyone the page names: the Agent, who started the Session, and who steered it. */
  private readonly principalIds = computed(
    () => {
      const session = this.session();
      const ids = this.activity().entries.flatMap((e) =>
        e.kind === 'steer' || e.kind === 'approval' ? e.principalId : [],
      );
      return session
        ? [...new Set([session.agent_id, session.delegator_principal_id, ...ids])].sort()
        : undefined;
    },
    { equal: (a, b) => a?.join() === b?.join() },
  );
  private readonly names = resource({
    params: () => this.principalIds(),
    loader: ({ params }) => this.principals.principals(params),
  });
  private readonly people = computed(
    () =>
      new Map(this.names.hasValue() ? this.names.value().map((p) => [p.id, p.display_name]) : []),
  );
  /** What the activity's IDs are called. */
  protected readonly labels = computed(
    () =>
      new Map([
        ...this.people(),
        ...this.sourceNames(),
        ...(this.workItem()?.acceptance_criteria ?? []).map((c) => [c.id, c.description] as const),
      ]),
  );
  protected readonly agentName = computed(
    () => this.people().get(this.session()?.agent_id ?? '') ?? 'The Agent',
  );
  protected readonly startedBy = computed(
    () => this.people().get(this.session()?.delegator_principal_id ?? '') ?? null,
  );

  /** The comment that started it, if it was not started in Ivaldi. */
  protected readonly comment = computed(() => {
    const url = this.session()?.trigger_url ?? '';
    return /^https?:\/\//.test(url) ? url : null;
  });

  protected readonly active = computed(() => {
    const session = this.session();
    return !!session && !hasEnded(session.status);
  });
  /** What the Session waits to be told. Once answered, it waits only for its worker. */
  protected readonly openQuestion = computed(() => {
    const session = this.session();
    const question = session?.status === 'waiting' ? session.question : undefined;
    return question && !question.answered_at ? question : null;
  });
  protected readonly openPlan = computed(() => {
    const question = this.openQuestion();
    return question?.kind === 'plan' ? question : null;
  });
  protected readonly statusWord = computed(() => {
    const session = this.session();
    return session ? statusLabel(session) : '';
  });
  protected readonly failureWords = computed(() => {
    const session = this.session();
    return session?.status === 'failed' ? explainFailure(session) : null;
  });

  /** People steer and stop their own Sessions; session.manage lets someone do it for any. */
  protected readonly canStop = computed(
    () =>
      this.granted().has('session.manage') ||
      (this.granted().has('session.create') &&
        this.session()?.delegator_principal_id === this.signIn.principalId()),
  );
  protected readonly canControl = computed(
    () =>
      this.canStop() &&
      (!this.session()?.claude_subscription ||
        this.session()?.delegator_principal_id === this.signIn.principalId()),
  );
  protected readonly canStartAnother = computed(() => {
    const item = this.workItem();
    return (
      this.granted().has('session.create') &&
      !!item &&
      !item.archived_at &&
      item.status !== 'done' &&
      item.status !== 'cancelled'
    );
  });
  protected readonly confirmingStop = signal(false);
  protected readonly stop = async () => {
    this.data.set(await this.api.stop(this.id()));
  };

  private readonly now = signal(Date.now());
  protected readonly elapsed = computed(() => {
    const session = this.session();
    const end = session?.ended_at ?? new Date(this.now()).toISOString();
    return formatElapsed(session?.started_at ?? session?.created_at, end);
  });

  protected readonly pullRequestIcons = pullRequestIcons;
  protected readonly pullRequestStatuses = pullRequestStatuses;
  protected readonly pullRequests = computed(() => {
    const byId = new Map(this.sources().map((s) => [s.id, s]));
    return this.activity().pullRequests.map((pullRequest) => {
      const source = byId.get(pullRequest.sourceId);
      return {
        ...pullRequest,
        repository: source?.full_name ?? '',
        commits: pullRequest.commits.map((sha) => ({
          sha,
          short: sha.slice(0, 7),
          url: source?.web_url ? `${source.web_url}/commit/${sha}` : null,
        })),
      };
    });
  });
  protected readonly cost = computed(() => {
    const usage = this.activity().usage;
    if (!usage) {
      return null;
    }
    const tokens = new Intl.NumberFormat('en-GB', { notation: 'compact' }).format(usage.tokens);
    // A model without a known price costs nothing here, which would mislead.
    const cost = usage.costUsd > 0 ? `$${usage.costUsd.toFixed(usage.costUsd < 0.1 ? 4 : 2)}` : '';
    return [`${tokens} tokens`, cost].filter(Boolean).join(' · ');
  });

  /** Panels beside the activity start open where there is room for them. */
  protected readonly wide =
    this.document.defaultView?.matchMedia?.('(min-width: 64rem)').matches ?? true;

  // Reading along.
  protected readonly atEnd = signal(true);

  constructor() {
    effect((onCleanup) => {
      const id = this.id();
      const stopped = new AbortController();
      onCleanup(() => stopped.abort());
      untracked(() => {
        this.events.set([]);
        void this.follow(id, stopped.signal);
      });
    });

    effect((onCleanup) => {
      if (!this.active()) {
        return;
      }
      this.now.set(Date.now());
      const timer = setInterval(() => this.now.set(Date.now()), 1000);
      onCleanup(() => clearInterval(timer));
    });

    effect((onCleanup) => {
      if (!this.data.error() || !this.session()) {
        return;
      }
      const timer = setTimeout(() => this.data.reload(), retryMs);
      onCleanup(() => clearTimeout(timer));
    });

    effect((onCleanup) => {
      if (this.session()?.status !== 'queued') {
        return;
      }
      const timer = setInterval(() => this.poolData.reload(), poolRefreshMs);
      onCleanup(() => clearInterval(timer));
    });
  }

  private follow(id: string, signal: AbortSignal): Promise<void> {
    return this.feed.follow(
      id,
      {
        state: (state) => this.feedState.set(state),
        events: (events) => this.append(events),
      },
      signal,
    );
  }

  private append(events: SessionEvent[]): void {
    // Someone who opens a Session in the middle starts at the top, and is taken along only once
    // they have gone to the end.
    const readingAlong = this.events().length > 0 && this.isAtEnd();
    this.events.update((all) => [...all, ...events]);
    const proposed = events.some((e) => e.kind === 'plan_proposed');
    if (proposed || events.some((e) => e.kind === 'status_changed' || e.body['question_id'])) {
      this.data.reload();
      this.poolData.reload();
    }
    const movesWorkItem = ['status_changed', 'tool_result', 'pull_request_changed'];
    if (events.some((e) => movesWorkItem.includes(e.kind))) {
      this.workItemData.reload();
    }
    afterNextRender(
      () => {
        if (readingAlong && proposed) {
          this.toPlan('instant');
        } else if (readingAlong) {
          this.toEnd('instant');
        }
        this.scrolled();
      },
      { injector: this.injector },
    );
  }

  protected scrolled(): void {
    this.atEnd.set(this.isAtEnd());
  }

  private isAtEnd(): boolean {
    const page = this.document.documentElement;
    return page.scrollHeight - page.scrollTop - page.clientHeight < nearEndPx;
  }

  /** A plan is read from its start, which the end of the page may be far below. */
  protected toPlan(behavior: ScrollBehavior = 'smooth'): void {
    const plans = this.document.querySelectorAll('[id^="plan-qst_"]');
    plans[plans.length - 1]?.scrollIntoView?.({ block: 'start', behavior });
  }

  protected toEnd(behavior: ScrollBehavior = 'smooth'): void {
    this.document.defaultView?.scrollTo?.({
      top: this.document.documentElement.scrollHeight,
      behavior,
    });
  }
}

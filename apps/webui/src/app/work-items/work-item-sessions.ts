import { Component, computed, effect, inject, input, output, resource } from '@angular/core';
import { RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucidePlay } from '@ng-icons/lucide';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { ApiError } from '../api/api-client';
import { SessionStatusLabel } from '../sessions/session-status';
import { explainFailure, hasEnded } from '../sessions/session-words';
import { Session, SessionsApi } from '../sessions/sessions-api';
import { formatDayAndTime, formatElapsed } from '../shared/dates';
import { latest } from '../shared/latest';
import { WorkItemDirectory } from './work-item-context';
import type { WorkItem } from './work-items-api';

/** How often the list looks again while one of its Sessions is running. */
const refreshMs = 5000;

/** The Work Item's Sessions, newest first, and the way to start one. */
@Component({
  selector: 'app-work-item-sessions',
  imports: [NgIcon, RouterLink, HlmButtonImports, SessionStatusLabel],
  providers: [provideIcons({ lucidePlay })],
  template: `
    @if (!forbidden()) {
      <section class="mt-10" aria-labelledby="sessions-title">
        <div class="mb-4 flex flex-wrap items-center justify-between gap-3">
          <h2 id="sessions-title" class="text-heading text-xl font-semibold">Sessions</h2>
          @if (canStart()) {
            <a hlmBtn size="sm" [routerLink]="startLink()">
              <ng-icon name="lucidePlay" aria-hidden="true" /> Start Session
            </a>
          }
        </div>
        @if (failed()) {
          <p role="alert" class="text-sm">
            Couldn’t load the Sessions.
            <button hlmBtn size="sm" variant="outline" type="button" (click)="data.reload()">
              Retry
            </button>
          </p>
        } @else if (rows().length > 0) {
          <ul class="border-border divide-border divide-y border-y">
            @for (row of rows(); track row.id) {
              <li
                class="hover:bg-muted/20 relative flex flex-wrap items-start gap-x-5 gap-y-1 py-4"
              >
                <app-session-status class="min-w-32 text-sm font-medium" [status]="row.status" />
                <a
                  class="focus-visible:after:ring-ring min-w-0 flex-1 basis-60 text-sm no-underline after:absolute after:inset-0 focus-visible:outline-none focus-visible:after:ring-2"
                  [routerLink]="['/sessions', row.id]"
                >
                  <span class="text-heading font-medium">{{ row.agent }}</span>
                  @if (row.note) {
                    <span class="text-muted-foreground mt-0.5 line-clamp-2 wrap-anywhere">{{
                      row.note
                    }}</span>
                  }
                </a>
                <span class="text-muted-foreground text-xs">{{ row.when }}</span>
              </li>
            }
          </ul>
          @if (more()) {
            <p class="text-muted-foreground mt-2 text-xs">The latest 20 are shown.</p>
          }
        } @else if (page()) {
          <p class="text-muted-foreground text-sm">
            No Agent has worked on this yet.
            @if (canStart()) {
              Start a Session to have one do it while you watch.
            }
          </p>
        }
      </section>
    }
  `,
})
export class WorkItemSessions {
  private readonly api = inject(SessionsApi);
  private readonly directory = inject(WorkItemDirectory);

  readonly item = input.required<WorkItem>();
  readonly canStart = input.required<boolean>();
  /** A Session changed status, which may have changed the Work Item too. */
  readonly moved = output();

  protected readonly data = resource({
    params: () => this.item().id,
    loader: ({ params }) => this.api.forWorkItem(params),
  });
  protected readonly page = latest(this.data, () => this.item().id);
  private readonly sessions = computed(() => this.page()?.items ?? []);
  protected readonly more = computed(() => !!this.page()?.has_next);
  protected readonly forbidden = computed(() => {
    const error = this.data.error();
    return error instanceof ApiError && error.status === 403;
  });
  protected readonly failed = computed(() => !this.page() && !!this.data.error());
  protected readonly startLink = computed(() => [
    '/projects',
    this.item().project_id,
    'work-items',
    this.item().number,
    'sessions',
    'new',
  ]);
  protected readonly rows = computed(() =>
    this.sessions().map((session) => ({
      id: session.id,
      status: session.status,
      agent: this.directory.name(session.agent_id),
      note: note(session),
      when: [
        formatDayAndTime(session.created_at),
        formatElapsed(session.started_at, session.ended_at),
      ]
        .filter(Boolean)
        .join(' · '),
    })),
  );

  private readonly active = computed(() => this.sessions().some((s) => !hasEnded(s.status)));
  private statuses: { item: string; value: string } | null = null;

  constructor() {
    effect((onCleanup) => {
      if (!this.active()) {
        return;
      }
      const timer = setInterval(() => this.data.reload(), refreshMs);
      onCleanup(() => clearInterval(timer));
    });
    effect(() => {
      if (!this.page()) {
        return;
      }
      const item = this.item().id;
      const value = this.sessions()
        .map((s) => `${s.id}:${s.status}`)
        .join();
      const before = this.statuses;
      this.statuses = { item, value };
      if (before?.item === item && before.value !== value) {
        this.moved.emit();
      }
    });
  }
}

/** The one line that says most about a Session: why it failed, its result, or what it was told. */
function note(session: Session): string {
  if (session.status === 'failed') {
    return explainFailure(session).what;
  }
  return session.summary || session.instructions;
}

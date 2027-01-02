import { NgTemplateOutlet } from '@angular/common';
import { Component, computed, input } from '@angular/core';
import { RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import {
  lucideChevronRight,
  lucideCircleAlert,
  lucideCircleCheck,
  lucideCircleSlash,
  lucideCircleX,
  lucideClipboardList,
  lucideGitMerge,
  lucideGitPullRequest,
  lucideGitPullRequestClosed,
  lucideLoaderCircle,
} from '@ng-icons/lucide';
import { formatDayAndTime, formatElapsed, formatTimeOfDay } from '../shared/dates';
import { MarkdownText } from '../shared/markdown-text';
import { pullRequestIcons, sessionStatuses } from './session-words';
import type { Entry, PlanState, StepState } from './transcript';

const stepLooks: Record<StepState, { icon: string; color: string; label: string }> = {
  running: { icon: 'lucideLoaderCircle', color: 'text-primary', label: 'Running' },
  done: { icon: 'lucideCircleCheck', color: 'text-muted-foreground', label: 'Done' },
  failed: { icon: 'lucideCircleX', color: 'text-red-700 dark:text-red-300', label: 'Failed' },
  unfinished: { icon: 'lucideCircleSlash', color: 'text-muted-foreground', label: 'Cut off' },
};

const planStates: Record<PlanState, string> = {
  waiting: 'Waiting for approval',
  approved: 'Approved',
  changes: 'Sent back with changes',
  replaced: 'Replaced by a newer plan',
};

/** One entry of a Session's activity: what the Agent said or did, or what a person told it. */
@Component({
  selector: 'app-session-entry',
  imports: [NgIcon, NgTemplateOutlet, MarkdownText, RouterLink],
  providers: [
    provideIcons({
      lucideChevronRight,
      lucideCircleAlert,
      lucideCircleCheck,
      lucideCircleSlash,
      lucideCircleX,
      lucideClipboardList,
      lucideGitMerge,
      lucideGitPullRequest,
      lucideGitPullRequestClosed,
      lucideLoaderCircle,
    }),
  ],
  host: { class: 'block min-w-0' },
  templateUrl: './session-entry.html',
})
export class SessionEntry {
  readonly entry = input.required<Entry>();
  /** What people, Sources, and acceptance criteria are called, by ID. */
  readonly names = input.required<ReadonlyMap<string, string>>();
  readonly agentName = input.required<string>();
  /** Whether the reader is offered an open question's choices elsewhere, to answer with. */
  readonly answering = input(false);

  protected readonly planStates = planStates;
  protected readonly statuses = sessionStatuses;
  protected readonly pullRequestIcons = pullRequestIcons;
  /** A pull request can be settled, or worked on again, days after the rest. */
  protected readonly settled = computed(() => {
    const entry = this.entry();
    return entry.kind === 'pull_request' && !['Opened', 'Added commits to'].includes(entry.change);
  });
  protected readonly dayAndTime = computed(() => formatDayAndTime(this.entry().at));
  protected readonly time = computed(() => formatTimeOfDay(this.entry().at));

  protected readonly step = computed(() => {
    const entry = this.entry();
    if (entry.kind !== 'step') {
      return null;
    }
    const named = entry.subjectId ? (this.names().get(entry.subjectId) ?? '') : '';
    const seconds = entry.endedAt ? (Date.parse(entry.endedAt) - Date.parse(entry.at)) / 1000 : 0;
    return {
      ...entry,
      subject: named || entry.subject,
      isCode: !named && !!entry.subject,
      took: seconds >= 2 ? formatElapsed(entry.at, entry.endedAt) : null,
      hasDetails: !!entry.input || !!entry.output,
      // A worker's own step that fails ends the Session, so its output is what the reader needs.
      open: !entry.tool && entry.state === 'failed',
      look: stepLooks[entry.state],
    };
  });
}

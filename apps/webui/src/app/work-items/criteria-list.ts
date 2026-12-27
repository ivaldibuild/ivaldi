import { Component, computed, inject, input, output } from '@angular/core';
import { RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import {
  lucidePlus,
  lucideArrowUp,
  lucideArrowDown,
  lucideTrash2,
  lucideCheck,
  lucideCircleCheck,
  lucideCircle,
  lucideUndo2,
  lucideBot,
} from '@ng-icons/lucide';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { formatDayAndTime } from '../shared/dates';
import { WorkItemDirectory } from './work-item-context';
import type { Action } from './work-item-dialog';
import type { Criterion, EvidenceKind } from './work-items-api';

@Component({
  selector: 'app-criteria-list',
  imports: [NgIcon, RouterLink, HlmButtonImports],
  providers: [
    provideIcons({
      lucidePlus,
      lucideArrowUp,
      lucideArrowDown,
      lucideTrash2,
      lucideCheck,
      lucideCircleCheck,
      lucideCircle,
      lucideUndo2,
      lucideBot,
    }),
  ],
  templateUrl: './criteria-list.html',
})
export class CriteriaList {
  readonly items = input.required<Criterion[]>();
  readonly editable = input.required<boolean>();
  readonly busy = input.required<boolean>();
  readonly error = input<string | null>();
  readonly action = output<Action>();
  /** Confirms or turns down what a Session proposed. */
  readonly answer = output<{ criterion: Criterion; confirmed: boolean }>();
  readonly reorder = output<{ criterion: Criterion; delta: number }>();
  protected readonly met = computed(() => this.items().filter((c) => c.met).length);
  protected readonly proposed = computed(() => this.items().filter((c) => c.proposal).length);
  protected readonly directory = inject(WorkItemDirectory);
  /** Evidence that is a web address is a link; anything else is only text. */
  protected link(reference: string): string | null {
    return /^https?:\/\/\S+$/.test(reference) ? reference : null;
  }
  protected readonly formatTime = formatDayAndTime;
  protected readonly evidenceLabels: Record<EvidenceKind, string> = {
    note: 'Note',
    check: 'Check',
    commit: 'Commit',
    pull_request: 'Pull request',
  };
}

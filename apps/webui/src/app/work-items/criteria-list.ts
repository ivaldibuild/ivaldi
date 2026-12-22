import { Component, computed, inject, input, output } from '@angular/core';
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
} from '@ng-icons/lucide';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { formatDayAndTime } from '../shared/dates';
import { WorkItemDirectory } from './work-item-context';
import type { Action } from './work-item-dialog';
import type { Criterion, EvidenceKind } from './work-items-api';

@Component({
  selector: 'app-criteria-list',
  imports: [NgIcon, HlmButtonImports],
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
  readonly reorder = output<{ criterion: Criterion; delta: number }>();
  protected readonly met = computed(() => this.items().filter((c) => c.met).length);
  protected readonly directory = inject(WorkItemDirectory);
  protected readonly formatTime = formatDayAndTime;
  protected readonly evidenceLabels: Record<EvidenceKind, string> = {
    note: 'Note',
    check: 'Check',
    commit: 'Commit',
    pull_request: 'Pull request',
  };
}

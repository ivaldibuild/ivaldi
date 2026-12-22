import { Component, input } from '@angular/core';
import { NgIcon, provideIcons } from '@ng-icons/core';
import {
  lucideCircle,
  lucideCircleDot,
  lucideCircleDashed,
  lucideCircleCheck,
  lucideCircleSlash,
  lucideCirclePause,
  lucideEye,
} from '@ng-icons/lucide';
import { Status } from './work-items-api';
import { statuses } from './work-item-context';

@Component({
  selector: 'app-work-status',
  imports: [NgIcon],
  providers: [
    provideIcons({
      lucideCircle,
      lucideCircleDot,
      lucideCircleDashed,
      lucideCircleCheck,
      lucideCircleSlash,
      lucideCirclePause,
      lucideEye,
    }),
  ],
  host: { class: 'inline-flex items-center gap-2 whitespace-nowrap text-sm' },
  template: `<ng-icon
      aria-hidden="true"
      [name]="icons[status()]"
      size="16"
      [class]="colors[status()]"
    />{{ labels[status()] }}`,
})
export class WorkStatus {
  readonly status = input.required<Status>();
  protected readonly labels = statuses;
  protected readonly icons = {
    open: 'lucideCircle',
    ready: 'lucideCircleDashed',
    in_progress: 'lucideCircleDot',
    in_review: 'lucideEye',
    blocked: 'lucideCirclePause',
    done: 'lucideCircleCheck',
    cancelled: 'lucideCircleSlash',
  };
  protected readonly colors = {
    open: 'text-muted-foreground',
    ready: 'text-sky-600 dark:text-sky-300',
    in_progress: 'text-primary',
    in_review: 'text-violet-600 dark:text-violet-300',
    blocked: 'text-red-700 dark:text-red-300',
    done: 'text-emerald-700 dark:text-emerald-300',
    cancelled: 'text-muted-foreground',
  };
}

import { Component, computed, input } from '@angular/core';
import { NgIcon, provideIcons } from '@ng-icons/core';
import {
  lucideCircleCheck,
  lucideCircleDashed,
  lucideCircleDot,
  lucideCirclePause,
  lucideCircleSlash,
  lucideCircleX,
  lucideLoaderCircle,
} from '@ng-icons/lucide';
import { statusLabel } from './session-words';
import type { Session, SessionStatus } from './sessions-api';

const looks: Record<SessionStatus, { icon: string; color: string }> = {
  queued: { icon: 'lucideCircleDashed', color: 'text-muted-foreground' },
  provisioning: { icon: 'lucideLoaderCircle', color: 'text-sky-700 dark:text-sky-300' },
  running: { icon: 'lucideCircleDot', color: 'text-primary' },
  waiting: { icon: 'lucideCirclePause', color: 'text-violet-700 dark:text-violet-300' },
  succeeded: { icon: 'lucideCircleCheck', color: 'text-emerald-700 dark:text-emerald-300' },
  failed: { icon: 'lucideCircleX', color: 'text-red-700 dark:text-red-300' },
  cancelled: { icon: 'lucideCircleSlash', color: 'text-muted-foreground' },
};

@Component({
  selector: 'app-session-status',
  imports: [NgIcon],
  providers: [
    provideIcons({
      lucideCircleCheck,
      lucideCircleDashed,
      lucideCircleDot,
      lucideCirclePause,
      lucideCircleSlash,
      lucideCircleX,
      lucideLoaderCircle,
    }),
  ],
  host: { class: 'inline-flex items-center gap-2 whitespace-nowrap text-sm' },
  template: `<ng-icon
      aria-hidden="true"
      size="16"
      [name]="look().icon"
      [class]="look().color"
      [class.motion-safe:animate-pulse]="status() === 'running'"
      [class.motion-safe:animate-spin]="status() === 'provisioning'"
    />{{ label() }}`,
})
export class SessionStatusLabel {
  readonly session = input.required<Pick<Session, 'status' | 'question'>>();
  protected readonly status = computed(() => this.session().status);
  protected readonly label = computed(() => statusLabel(this.session()));
  protected readonly look = computed(() => looks[this.status()]);
}

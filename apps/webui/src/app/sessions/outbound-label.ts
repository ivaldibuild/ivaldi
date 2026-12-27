import { booleanAttribute, Component, computed, input } from '@angular/core';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideCircleQuestionMark, lucideShieldAlert, lucideShieldCheck } from '@ng-icons/lucide';
import { outboundWords } from './session-words';
import type { Outbound } from './sessions-api';

const icons: Record<Outbound, string> = {
  blocked: 'lucideShieldCheck',
  open: 'lucideShieldAlert',
  unknown: 'lucideCircleQuestionMark',
};

/** Whether a pool's sandboxes can reach the internet by themselves, and what that means. */
@Component({
  selector: 'app-outbound-label',
  imports: [NgIcon],
  providers: [provideIcons({ lucideCircleQuestionMark, lucideShieldAlert, lucideShieldCheck })],
  template: `
    <span class="inline-flex items-center gap-1.5 text-sm">
      <ng-icon
        size="15"
        aria-hidden="true"
        [name]="icon()"
        [class.text-amber-700]="outbound() === 'open'"
        [class.dark:text-amber-300]="outbound() === 'open'"
      />{{ words().label }}
    </span>
    @if (explained()) {
      <span class="text-muted-foreground mt-1 block text-xs">{{ words().detail }}</span>
    }
  `,
})
export class OutboundLabel {
  readonly outbound = input.required<Outbound>();
  readonly explained = input(false, { transform: booleanAttribute });
  protected readonly icon = computed(() => icons[this.outbound()]);
  protected readonly words = computed(() => outboundWords[this.outbound()]);
}

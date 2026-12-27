import { Component, computed, inject, input, signal } from '@angular/core';
import { form, FormField } from '@angular/forms/signals';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { RequestStatus } from '../shared/request-status';
import { SessionsApi, SessionStatus } from './sessions-api';

/** Tells a running Session something. Ctrl or Command with Enter sends it. */
@Component({
  selector: 'app-steer-box',
  imports: [FormField, HlmButtonImports],
  template: `
    <form class="flex flex-col gap-2" (submit)="send($event)">
      <label class="sr-only" for="steer-message">Message to {{ agentName() }}</label>
      <div class="flex items-end gap-2">
        <textarea
          id="steer-message"
          rows="2"
          class="border-input bg-background text-foreground placeholder:text-muted-foreground focus-visible:ring-ring field-sizing-content max-h-48 min-h-16 min-w-0 flex-1 resize-none border px-3 py-2 text-base focus-visible:ring-2 focus-visible:outline-none md:text-sm"
          aria-describedby="steer-hint"
          [placeholder]="'Tell ' + agentName() + ' something…'"
          [formField]="fields.message"
          (keydown.control.enter)="send($event)"
          (keydown.meta.enter)="send($event)"
        ></textarea>
        <button hlmBtn size="lg" type="submit" [disabled]="empty() || request.saving()">
          {{ request.saving() ? 'Sending…' : 'Send' }}
        </button>
      </div>
      <p id="steer-hint" class="text-muted-foreground text-xs">
        {{ hint() }}<span class="hidden md:inline"> Ctrl or ⌘ with Enter sends it.</span>
      </p>
      @if (request.error(); as message) {
        <p role="alert" class="text-destructive-text text-sm">{{ message }}</p>
      }
      <p class="sr-only" role="status">{{ notice() }}</p>
    </form>
  `,
})
export class SteerBox {
  private readonly api = inject(SessionsApi);

  readonly sessionId = input.required<string>();
  readonly status = input.required<SessionStatus>();
  readonly agentName = input.required<string>();

  private readonly draft = signal({ message: '' });
  protected readonly fields = form(this.draft);
  protected readonly empty = computed(() => !this.draft().message.trim());
  protected readonly request = new RequestStatus();
  protected readonly notice = signal('');
  protected readonly hint = computed(() =>
    this.status() === 'queued' || this.status() === 'provisioning'
      ? 'It gets this when it starts.'
      : 'It reads this at its next step, without stopping.',
  );

  protected async send(event: Event): Promise<void> {
    event.preventDefault();
    if (this.empty() || this.request.saving()) {
      return;
    }
    const message = this.draft().message.trim();
    this.notice.set('');
    if (await this.request.run(() => this.api.steer(this.sessionId(), message))) {
      this.draft.set({ message: '' });
      this.notice.set('Sent');
    }
  }
}

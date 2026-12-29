import { Component, computed, inject, input, output, signal } from '@angular/core';
import { form, FormField } from '@angular/forms/signals';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideCheck } from '@ng-icons/lucide';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { formatDayAndTime } from '../shared/dates';
import { RequestStatus } from '../shared/request-status';
import { Question, Session, SessionsApi, SessionStatus } from './sessions-api';

/** Tells a Session something, answers its question, or decides on its plan. Ctrl or Command with Enter sends it. */
@Component({
  selector: 'app-steer-box',
  imports: [FormField, NgIcon, HlmButtonImports],
  providers: [provideIcons({ lucideCheck })],
  template: `
    <form class="flex flex-col gap-2" (submit)="send($event)">
      @if (plan(); as p) {
        <button
          hlmBtn
          size="lg"
          type="button"
          class="md:self-start"
          [disabled]="request.saving()"
          (click)="approve(p.id)"
        >
          <ng-icon name="lucideCheck" aria-hidden="true" /> Approve plan
        </button>
      }
      @if (question()?.choices?.length) {
        <div class="flex flex-wrap gap-2" role="group" aria-label="Answer with">
          @for (choice of question()!.choices; track choice) {
            <button
              hlmBtn
              variant="outline"
              type="button"
              class="h-auto min-h-9 max-w-full py-1.5 text-left whitespace-normal wrap-anywhere"
              [disabled]="request.saving()"
              (click)="say(choice)"
            >
              {{ choice }}
            </button>
          }
        </div>
      }
      <label class="sr-only" for="steer-message"
        >{{ plan() ? 'Changes to the plan of' : question() ? 'Answer for' : 'Message to' }}
        {{ agentName() }}</label
      >
      <div class="flex items-end gap-2">
        <textarea
          id="steer-message"
          rows="2"
          class="border-input bg-background text-foreground placeholder:text-muted-foreground focus-visible:ring-ring field-sizing-content max-h-48 min-h-16 min-w-0 flex-1 resize-none border px-3 py-2 text-base focus-visible:ring-2 focus-visible:outline-none md:text-sm"
          aria-describedby="steer-hint"
          [placeholder]="placeholder()"
          [formField]="fields.message"
          (keydown.control.enter)="send($event)"
          (keydown.meta.enter)="send($event)"
        ></textarea>
        <button
          hlmBtn
          size="lg"
          type="submit"
          [variant]="plan() ? 'outline' : 'default'"
          [disabled]="empty() || request.saving()"
        >
          {{
            request.saving()
              ? 'Sending…'
              : plan()
                ? 'Ask for changes'
                : question()
                  ? 'Answer'
                  : 'Send'
          }}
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
  /** The question it waits on, if any. */
  readonly question = input<Question | null>(null);
  /** The question, when it is a plan to decide on. */
  protected readonly plan = computed(() => {
    const question = this.question();
    return question?.kind === 'plan' ? question : null;
  });
  /** The Session as it is once it has been told. */
  readonly sent = output<Session>();

  private readonly draft = signal({ message: '' });
  protected readonly fields = form(this.draft);
  protected readonly empty = computed(() => !this.draft().message.trim());
  protected readonly request = new RequestStatus();
  protected readonly notice = signal('');
  protected readonly placeholder = computed(() => {
    const question = this.question();
    if (!question) {
      return `Tell ${this.agentName()} something…`;
    }
    if (this.plan()) {
      return 'Or say what to change…';
    }
    return question.choices.length > 0 ? 'Or write another answer…' : 'Write your answer…';
  });
  protected readonly hint = computed(() => {
    const question = this.question();
    if (this.plan()) {
      return `Nothing is changed until you approve. The Session fails if nobody decides by ${formatDayAndTime(question!.answer_by)}.`;
    }
    if (question) {
      return `The Session fails if nobody answers by ${formatDayAndTime(question.answer_by)}.`;
    }
    return this.status() === 'queued' || this.status() === 'provisioning'
      ? 'It gets this when it starts.'
      : 'It reads this at its next step, without stopping.';
  });

  protected async send(event: Event): Promise<void> {
    event.preventDefault();
    if (this.empty() || this.request.saving()) {
      return;
    }
    if (await this.say(this.draft().message.trim())) {
      this.draft.set({ message: '' });
    }
  }

  protected say(message: string): Promise<boolean> {
    return this.tell(() => this.api.steer(this.sessionId(), message), 'Sent');
  }

  protected approve(questionId: string): Promise<boolean> {
    return this.tell(() => this.api.approvePlan(this.sessionId(), questionId), 'Plan approved');
  }

  private async tell(work: () => Promise<Session>, notice: string): Promise<boolean> {
    this.notice.set('');
    const told = await this.request.run(async () => this.sent.emit(await work()));
    if (told) {
      this.notice.set(notice);
    }
    return told;
  }
}

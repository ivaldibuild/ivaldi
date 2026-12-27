import { AfterViewInit, Component, ElementRef, input, output, viewChild } from '@angular/core';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { RequestStatus } from './request-status';

/**
 * Asks before doing something that can't be undone. It stays open, with the reason, when the
 * work fails. Its content says what will happen.
 */
@Component({
  selector: 'app-confirm-dialog',
  imports: [HlmButtonImports],
  styles: `
    dialog::backdrop {
      background: var(--overlay);
    }
  `,
  template: `
    <dialog
      #dialog
      class="bg-background border-border text-foreground m-auto w-[min(30rem,92vw)] border p-6"
      aria-labelledby="confirm-title"
      (cancel)="cancel($event)"
    >
      <div class="flex flex-col gap-5">
        <h2 id="confirm-title" class="text-heading text-xl font-semibold">{{ heading() }}</h2>
        <div class="text-sm leading-relaxed"><ng-content /></div>
        @if (request.error(); as message) {
          <p role="alert" class="text-destructive-text text-sm">{{ message }}</p>
        }
        <div class="flex flex-wrap justify-end gap-2">
          <button
            hlmBtn
            variant="outline"
            type="button"
            [disabled]="request.saving()"
            (click)="cancel($event)"
          >
            {{ cancelLabel() }}
          </button>
          <button
            hlmBtn
            variant="destructive"
            type="button"
            [disabled]="request.saving()"
            (click)="confirm()"
          >
            {{ request.saving() ? busyLabel() : confirmLabel() }}
          </button>
        </div>
      </div>
    </dialog>
  `,
})
export class ConfirmDialog implements AfterViewInit {
  private readonly dialog = viewChild.required<ElementRef<HTMLDialogElement>>('dialog');

  readonly heading = input.required<string>();
  readonly confirmLabel = input.required<string>();
  readonly busyLabel = input('Working…');
  readonly cancelLabel = input('Cancel');
  /** What confirming does. */
  readonly work = input.required<() => Promise<unknown>>();
  readonly closed = output();

  protected readonly request = new RequestStatus();

  ngAfterViewInit(): void {
    this.dialog().nativeElement.showModal();
  }

  protected cancel(event: Event): void {
    event.preventDefault();
    if (!this.request.saving()) {
      this.close();
    }
  }

  protected async confirm(): Promise<void> {
    if (await this.request.run(this.work())) {
      this.close();
    }
  }

  private close(): void {
    this.dialog().nativeElement.close();
    this.closed.emit();
  }
}

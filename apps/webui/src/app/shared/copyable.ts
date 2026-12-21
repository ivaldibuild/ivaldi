import { Component, computed, DOCUMENT, inject, input, signal } from '@angular/core';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideCheck, lucideCopy } from '@ng-icons/lucide';

/**
 * A long identifier, such as a digest or a Deployment ID, shown short with the whole value in its
 * title and a button that copies the whole value. A value too long to shorten still wraps rather
 * than widening the page.
 */
@Component({
  selector: 'app-copyable',
  imports: [NgIcon],
  providers: [provideIcons({ lucideCheck, lucideCopy })],
  host: { class: 'inline-flex max-w-full min-w-0 items-center gap-1 align-middle' },
  template: `
    <code class="min-w-0 break-all" [attr.title]="value()">{{ shown() }}</code>
    <button
      type="button"
      class="text-muted-foreground hover:text-foreground focus-visible:ring-ring inline-flex size-6 shrink-0 items-center justify-center rounded-sm focus-visible:ring-2 focus-visible:outline-none"
      [attr.aria-label]="copied() ? 'Copied' : 'Copy ' + (label() || 'the full value')"
      (click)="copy()"
    >
      <ng-icon [name]="copied() ? 'lucideCheck' : 'lucideCopy'" size="14" aria-hidden="true" />
    </button>
    <span class="sr-only" aria-live="polite">{{ notice() }}</span>
  `,
})
export class Copyable {
  private readonly document = inject(DOCUMENT);

  /** The whole value, which the button copies. */
  readonly value = input.required<string>();
  /** What to show instead of the whole value, such as a short digest. */
  readonly display = input<string | null>(null);
  /** What the value is, for the button's name: "Copy the Deployment ID". */
  readonly label = input('');

  protected readonly shown = computed(() => this.display() ?? this.value());
  protected readonly copied = signal(false);
  protected readonly notice = signal('');

  protected async copy(): Promise<void> {
    try {
      const clipboard = this.document.defaultView?.navigator.clipboard;
      if (!clipboard) {
        throw new Error('no clipboard');
      }
      await clipboard.writeText(this.value());
      this.copied.set(true);
      this.notice.set('Copied');
    } catch {
      this.copied.set(false);
      this.notice.set('Copying was blocked. Select the value and copy it yourself.');
    }
  }
}

import { Component, DOCUMENT, inject, input, signal } from '@angular/core';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideCheck, lucideCopy } from '@ng-icons/lucide';
import { HlmButtonImports } from '@spartan-ng/helm/button';

/** Text to take elsewhere, such as a command or a file, with a button that copies all of it. */
@Component({
  selector: 'app-code-block',
  imports: [NgIcon, HlmButtonImports],
  providers: [provideIcons({ lucideCheck, lucideCopy })],
  host: { class: 'flex min-w-0 flex-col gap-2' },
  template: `
    <div class="flex items-center justify-between gap-2">
      <h3 class="text-heading text-sm font-semibold">{{ heading() }}</h3>
      <button
        hlmBtn
        variant="outline"
        size="sm"
        type="button"
        [attr.aria-label]="'Copy: ' + heading()"
        (click)="copy()"
      >
        <ng-icon [name]="copied() ? 'lucideCheck' : 'lucideCopy'" aria-hidden="true" />
        {{ copied() ? 'Copied' : 'Copy' }}
      </button>
    </div>
    <pre
      class="bg-muted overflow-x-auto p-3 text-[13px] leading-relaxed"
      tabindex="0"
      [attr.aria-label]="heading()"
    ><code>{{ text() }}</code></pre>
    <p class="text-sm empty:hidden" role="status">{{ problem() }}</p>
  `,
})
export class CodeBlock {
  private readonly document = inject(DOCUMENT);

  readonly heading = input.required<string>();
  readonly text = input.required<string>();

  protected readonly copied = signal(false);
  protected readonly problem = signal('');

  protected async copy(): Promise<void> {
    this.problem.set('');
    try {
      await this.document.defaultView!.navigator.clipboard.writeText(this.text());
      this.copied.set(true);
    } catch {
      this.copied.set(false);
      this.problem.set('Copying was blocked. Select the text and copy it yourself.');
    }
  }
}

import {
  booleanAttribute,
  Component,
  computed,
  ElementRef,
  input,
  model,
  output,
  signal,
  viewChild,
} from '@angular/core';
import { FormValueControl } from '@angular/forms/signals';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideChevronDown } from '@ng-icons/lucide';
import {
  BrnAutocompleteAnchor,
  BrnAutocompleteInput,
  BrnAutocompleteSearch,
} from '@spartan-ng/brain/autocomplete';
import { HlmAutocompleteImports } from '@spartan-ng/helm/autocomplete';
import { HlmInputImports } from '@spartan-ng/helm/input';

/** The most suggestions shown at once; typing narrows them down. */
const maxShown = 100;

/** A box for a model's name that suggests some, and takes any other that is typed. */
@Component({
  selector: 'app-model-input',
  imports: [
    BrnAutocompleteAnchor,
    BrnAutocompleteInput,
    HlmAutocompleteImports,
    HlmInputImports,
    NgIcon,
  ],
  providers: [provideIcons({ lucideChevronDown })],
  host: { class: 'block' },
  templateUrl: './model-input.html',
})
export class ModelInput implements FormValueControl<string> {
  readonly value = model('');
  readonly touched = input(false, { transform: booleanAttribute });
  /** Tells the form that the box was left. */
  readonly touch = output<void>();
  readonly invalid = input(false, { transform: booleanAttribute });
  readonly inputId = input.required<string>();
  readonly describedBy = input<string>();
  readonly suggestions = input.required<string[]>();

  private readonly box = viewChild.required<ElementRef<HTMLInputElement>>('box');
  private readonly autocomplete = viewChild.required(BrnAutocompleteSearch);

  /** What was typed since the list opened; before that, every suggestion is shown. */
  protected readonly typed = signal('');
  private readonly matching = computed(() => {
    const words = this.typed().toLowerCase().split(/\s+/).filter(Boolean);
    return this.suggestions().filter((name) => {
      const lower = name.toLowerCase();
      return words.every((word) => lower.includes(word));
    });
  });
  protected readonly shown = computed(() => this.matching().slice(0, maxShown));
  protected readonly hiddenCount = computed(() => this.matching().length - this.shown().length);

  focus(options?: FocusOptions): void {
    this.box().nativeElement.focus(options);
  }

  protected open(): void {
    this.autocomplete().open();
  }

  protected toggle(): void {
    this.focus();
    this.autocomplete().toggle();
  }

  protected stateChanged(state: 'open' | 'closed'): void {
    if (state === 'closed') {
      this.typed.set('');
    } else if (this.suggestions().length === 0) {
      this.autocomplete().close();
    }
  }
}

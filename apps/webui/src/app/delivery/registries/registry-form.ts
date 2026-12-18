import { Component, computed, inject, input, linkedSignal, output } from '@angular/core';
import { form, FormField, minLength, pattern, required, submit } from '@angular/forms/signals';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { Environment, Registry, RegistryKind, RuntimeAgentChartSources } from '../../api/models';
import { RequestStatus } from '../../shared/request-status';
import { WorkspaceContext } from '../workspace-context';
import { RegistriesApi } from './registries-api';
import {
  chartSourceWarnings,
  chartSourceWarningText,
  registryKindLabel,
  registryKinds,
} from './registry-kinds';

/**
 * Adds a Registry, or renames one or moves it to a new address. A Registry's kind never changes:
 * an OCI registry and a Helm chart repository are fetched from in different ways.
 */
@Component({
  selector: 'app-registry-form',
  imports: [
    FormField,
    HlmAlertImports,
    HlmButtonImports,
    HlmFieldImports,
    HlmInputImports,
    HlmSpinnerImports,
  ],
  template: `
    <form
      class="border-border grid gap-4 border p-5 md:grid-cols-2"
      novalidate
      [attr.aria-labelledby]="ids().heading"
      (submit)="save($event)"
    >
      <h2 [id]="ids().heading" class="text-heading text-lg font-semibold md:col-span-2">
        {{ existing() ? 'Change ' + existing()!.display_name : 'Add a registry' }}
      </h2>
      @if (status.error(); as message) {
        <div hlmAlert variant="destructive" role="alert" class="md:col-span-2">
          <p hlmAlertDescription>{{ message }}</p>
        </div>
      }
      <div hlmField>
        <label hlmFieldLabel [for]="ids().name">Name</label>
        <input
          hlmInput
          [id]="ids().name"
          placeholder="Charts"
          [formField]="registry.display_name"
        />
        @if (registry.display_name().touched() && registry.display_name().invalid()) {
          <hlm-field-error forceShow>{{
            registry.display_name().errors()[0].message
          }}</hlm-field-error>
        }
      </div>
      @if (existing(); as current) {
        <div hlmField>
          <span hlmFieldLabel>Kind</span>
          <p class="text-sm">{{ kindLabel(current.kind) }}</p>
        </div>
      } @else {
        <div hlmField>
          <label hlmFieldLabel [for]="ids().kind">Kind</label>
          <select
            class="border-input bg-background text-foreground h-9 border px-2"
            [id]="ids().kind"
            [attr.aria-describedby]="ids().hint"
            [formField]="registry.kind"
          >
            @for (kind of kinds; track kind.value) {
              <option [value]="kind.value">{{ kind.label }}</option>
            }
          </select>
        </div>
      }
      <p [id]="ids().hint" class="text-muted-foreground text-sm md:col-span-2">{{ kind().hint }}</p>
      <div hlmField class="md:col-span-2">
        <label hlmFieldLabel [for]="ids().url">Address</label>
        <input
          hlmInput
          type="url"
          [id]="ids().url"
          [placeholder]="kind().placeholder"
          [formField]="registry.url"
        />
        @if (registry.url().touched() && registry.url().invalid()) {
          <hlm-field-error forceShow>{{ registry.url().errors()[0].message }}</hlm-field-error>
        }
      </div>
      @if (warnings().length > 0) {
        <div hlmAlert role="note" class="md:col-span-2">
          <h3 hlmAlertTitle>Some runtime agents couldn't fetch from it</h3>
          <ul hlmAlertDescription class="list-disc pl-5">
            @for (warning of warnings(); track warning) {
              <li>{{ warning }}</li>
            }
          </ul>
          <p hlmAlertDescription>It can still be added.</p>
        </div>
      }
      @if (existing()?.kind === 'helm_http') {
        <p class="text-sm md:col-span-2" role="note">
          Moving a chart repository changes where every Release's chart is fetched from, the older
          ones too. Each chart is still checked against the digest its Release recorded, so the new
          address must serve the same archives.
        </p>
      }
      <div class="flex flex-wrap gap-2 md:col-span-2">
        <button hlmBtn type="submit" [disabled]="status.saving()">
          @if (status.saving()) {
            <hlm-spinner aria-hidden="true" /> Saving…
          } @else {
            {{ existing() ? 'Save registry' : 'Add registry' }}
          }
        </button>
        <button hlmBtn variant="outline" type="button" (click)="cancelled.emit()">Cancel</button>
      </div>
    </form>
  `,
})
export class RegistryForm {
  private readonly api = inject(RegistriesApi);
  private readonly context = inject(WorkspaceContext);

  /** The Registry to change; a new one is added without it. */
  readonly existing = input<Registry | null>(null);
  /** Where the runtime agents serving the Workspace fetch charts from, to warn about a new kind. */
  readonly runtimeAgents = input<RuntimeAgentChartSources[]>([]);
  readonly environments = input<Environment[]>([]);
  readonly saved = output<Registry>();
  readonly cancelled = output<void>();

  protected readonly kinds = registryKinds;
  protected readonly kindLabel = registryKindLabel;
  protected readonly status = new RequestStatus();

  private readonly model = linkedSignal(() => {
    const registry = this.existing();
    return {
      display_name: registry?.display_name ?? '',
      kind: registry?.kind ?? ('oci' as RegistryKind),
      url: registry?.url ?? '',
    };
  });
  protected readonly registry = form(this.model, (path) => {
    required(path.display_name, { message: 'Name the registry.' });
    minLength(path.display_name, 3, { message: 'Use at least 3 characters.' });
    required(path.url, { message: 'Give its address.' });
    pattern(path.url, /^https?:\/\/[^\s/?#]+[^\s?#]*$/, {
      message: 'Give an https or http address, without credentials, a query, or a fragment.',
    });
  });
  protected readonly kind = computed(
    () => registryKinds.find((k) => k.value === this.model().kind) ?? registryKinds[0],
  );
  /**
   * The Clusters whose runtime agents couldn't fetch from the Registry being added. A Registry
   * being changed keeps its kind, and the page already warns about it.
   */
  protected readonly warnings = computed(() =>
    this.existing()
      ? []
      : chartSourceWarnings(this.model().kind, this.runtimeAgents()).map((w) =>
          chartSourceWarningText(
            w,
            (id) => this.environments().find((e) => e.id === id)?.display_name ?? id,
          ),
        ),
  );
  /** Ids are per form, since one Registry's form can be open beside the add form. */
  protected readonly ids = computed(() => {
    const prefix = `registry-${this.existing()?.id ?? 'new'}`;
    return {
      heading: `${prefix}-heading`,
      name: `${prefix}-name`,
      kind: `${prefix}-kind`,
      hint: `${prefix}-hint`,
      url: `${prefix}-url`,
    };
  });

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.registry, async () => {
      const fields = this.model();
      const existing = this.existing();
      const workspaceId = this.context.current()?.id;
      const display_name = fields.display_name.trim();
      const url = fields.url.trim();
      let saved: Registry | undefined;
      await this.status.run(async () => {
        if (existing) {
          saved = await this.api.update(existing.id, { display_name, url });
        } else if (workspaceId) {
          saved = await this.api.create(workspaceId, { display_name, kind: fields.kind, url });
        }
      });
      if (saved) {
        this.saved.emit(saved);
      }
      return undefined;
    });
  }
}

import { Component, inject, input, linkedSignal, output, signal } from '@angular/core';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApprovalRule, ApprovalRuleLevel, Environment, Tier } from '../../api/models';
import { RequestStatus } from '../../shared/request-status';
import { tierOptions } from '../pages/environments-page';
import { ApprovalRulesApi } from './approval-rules-api';

/** The most characters a rule's reason may have, as the control plane allows. */
export const maxReasonLength = 500;

/**
 * Adds an approval rule, or changes one's tiers, Environments, reason, and whether it lets a
 * rollback to the previous Release start at once. A rule's level is chosen when it is added and
 * never changes.
 */
@Component({
  selector: 'app-approval-rule-form',
  imports: [HlmAlertImports, HlmButtonImports, HlmFieldImports, HlmInputImports, HlmSpinnerImports],
  templateUrl: './rule-form.html',
})
export class ApprovalRuleForm {
  private readonly api = inject(ApprovalRulesApi);

  readonly workspaceId = input.required<string>();
  /** The Workspace's Environments, which a rule can name. */
  readonly environments = input.required<Environment[]>();
  /** The rule being changed; a new one is added without it. */
  readonly existing = input<ApprovalRule | null>(null);
  /** Whether the reader may add a rule for the whole Organization. */
  readonly canChooseOrganization = input(false);
  readonly saved = output<ApprovalRule>();
  readonly cancelled = output<void>();

  protected readonly tierOptions = tierOptions;
  protected readonly maxReasonLength = maxReasonLength;

  protected readonly level = signal<ApprovalRuleLevel>('workspace');
  protected readonly tiers = linkedSignal<Tier[]>(
    () => this.existing()?.environment_tiers ?? ['production'],
  );
  protected readonly environmentIds = linkedSignal(() => this.existing()?.environment_ids ?? []);
  protected readonly reason = linkedSignal(() => this.existing()?.reason ?? '');
  protected readonly exemptRollbacks = linkedSignal(
    () => this.existing()?.exempt_rollbacks ?? false,
  );
  protected readonly invalid = signal<string | null>(null);
  protected readonly status = new RequestStatus();

  /** The id prefix of this form's fields, unique on a page that shows several forms. */
  protected idFor(field: string): string {
    return `${this.existing()?.id ?? 'new-rule'}-${field}`;
  }

  protected toggleTier(tier: Tier, event: Event): void {
    const checked = (event.target as HTMLInputElement).checked;
    this.tiers.update((tiers) => (checked ? [...tiers, tier] : tiers.filter((t) => t !== tier)));
  }

  protected toggleEnvironment(id: string, event: Event): void {
    const checked = (event.target as HTMLInputElement).checked;
    this.environmentIds.update((ids) =>
      checked ? [...ids, id] : ids.filter((other) => other !== id),
    );
  }

  protected setLevel(event: Event): void {
    this.level.set((event.target as HTMLSelectElement).value as ApprovalRuleLevel);
  }

  protected setReason(event: Event): void {
    this.reason.set((event.target as HTMLInputElement).value);
  }

  protected setExemptRollbacks(event: Event): void {
    this.exemptRollbacks.set((event.target as HTMLInputElement).checked);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const fields = {
      environment_tiers: this.tiers(),
      environment_ids: this.environmentIds(),
      reason: this.reason().trim(),
      exempt_rollbacks: this.exemptRollbacks(),
    };
    if (fields.environment_tiers.length === 0 && fields.environment_ids.length === 0) {
      this.invalid.set('Choose at least one tier or Environment.');
      return;
    }
    if (fields.reason.length > maxReasonLength) {
      this.invalid.set(`Use at most ${maxReasonLength} characters for the reason.`);
      return;
    }
    this.invalid.set(null);
    const existing = this.existing();
    let rule: ApprovalRule | undefined;
    const done = await this.status.run(async () => {
      rule = existing
        ? await this.api.update(existing.id, fields)
        : await this.api.create(this.level() === 'workspace' ? this.workspaceId() : null, fields);
    });
    if (done && rule) {
      this.saved.emit(rule);
    }
  }
}

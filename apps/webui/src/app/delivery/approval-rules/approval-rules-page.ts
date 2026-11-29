import { NgTemplateOutlet } from '@angular/common';
import { Component, computed, inject, resource, signal } from '@angular/core';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucidePlus } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmBadgeImports } from '@spartan-ng/helm/badge';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../../api/api-client';
import { ApprovalRule } from '../../api/models';
import { PermissionsApi } from '../../api/permissions-api';
import { RequestStatus } from '../../shared/request-status';
import { DeliveryApi } from '../delivery-api';
import { PageHeader } from '../page-header';
import { WorkspaceContext } from '../workspace-context';
import { ApprovalRulesApi } from './approval-rules-api';
import { ruleMatches } from './approval-rules';
import { ApprovalRuleForm } from './rule-form';

/**
 * The approval rules in effect in the Workspace: its Organisation's, which apply in every
 * Workspace, and its own. A rule makes Deployments to the Environments it matches wait for a
 * person who didn't ask to approve them. Each level's rules are managed with policy.manage there,
 * so a Workspace admin sees the Organisation's rules but can't change them.
 */
@Component({
  selector: 'app-approval-rules-page',
  imports: [
    NgIcon,
    NgTemplateOutlet,
    PageHeader,
    ApprovalRuleForm,
    HlmAlertImports,
    HlmBadgeImports,
    HlmButtonImports,
    HlmSpinnerImports,
  ],
  providers: [provideIcons({ lucidePlus })],
  templateUrl: './approval-rules-page.html',
})
export class ApprovalRulesPage {
  private readonly api = inject(ApprovalRulesApi);
  private readonly delivery = inject(DeliveryApi);
  private readonly permissions = inject(PermissionsApi);
  protected readonly context = inject(WorkspaceContext);

  protected readonly data = resource({
    params: () => {
      const workspace = this.context.current();
      return workspace
        ? { workspaceId: workspace.id, organizationId: workspace.organization_id }
        : undefined;
    },
    loader: async ({ params: { workspaceId, organizationId } }) => {
      const none = () => new Set<string>();
      const [rules, environments, inWorkspace, inOrganization] = await Promise.all([
        this.api.list(workspaceId, true),
        this.delivery.environments(workspaceId),
        this.permissions.granted(workspaceId, ['policy.manage']).catch(none),
        this.permissions.granted(organizationId, ['policy.manage']).catch(none),
      ]);
      return {
        rules,
        environments,
        canManageWorkspace: inWorkspace.has('policy.manage'),
        canManageOrganization: inOrganization.has('policy.manage'),
      };
    },
  });

  private readonly loaded = computed(() => (this.data.hasValue() ? this.data.value() : undefined));
  protected readonly workspaceId = computed(() => this.context.current()?.id ?? '');
  protected readonly environments = computed(() => this.loaded()?.environments ?? []);
  protected readonly canManageOrganization = computed(
    () => this.loaded()?.canManageOrganization ?? false,
  );
  protected readonly canAdd = computed(
    () => (this.loaded()?.canManageWorkspace ?? false) || this.canManageOrganization(),
  );

  private readonly items = computed(() =>
    (this.loaded()?.rules ?? []).map((rule) => ({
      rule,
      matches: ruleMatches(rule, (id) => this.environmentName(id)),
      canManage:
        rule.level === 'organization'
          ? this.canManageOrganization()
          : (this.loaded()?.canManageWorkspace ?? false),
    })),
  );
  protected readonly organizationRules = computed(() =>
    this.items().filter((i) => i.rule.level === 'organization'),
  );
  protected readonly workspaceRules = computed(() =>
    this.items().filter((i) => i.rule.level === 'workspace'),
  );

  protected readonly failure = computed(() => {
    const error = this.data.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  /** An Environment's name, or its ID when it's in another Workspace or archived. */
  private environmentName(id: string): string {
    return this.environments().find((e) => e.id === id)?.display_name ?? id;
  }

  // Adding a rule, or changing one: one form is open at a time.
  protected readonly adding = signal(false);
  protected readonly editing = signal<string | null>(null);

  protected startAdding(): void {
    this.editing.set(null);
    this.adding.set(true);
  }

  protected startEditing(id: string): void {
    this.adding.set(false);
    this.confirming.set(null);
    this.editing.set(id);
  }

  protected saved(): void {
    this.adding.set(false);
    this.editing.set(null);
    this.data.reload();
  }

  // Archiving a rule, after a confirmation, and restoring one.
  protected readonly confirming = signal<string | null>(null);
  protected readonly changeStatus = new RequestStatus();

  protected confirm(id: string): void {
    this.changeStatus.error.set(null);
    this.editing.set(null);
    this.confirming.set(id);
  }

  protected async archive(rule: ApprovalRule): Promise<void> {
    if (await this.changeStatus.run(() => this.api.archive(rule.id))) {
      this.confirming.set(null);
      this.data.reload();
    }
  }

  protected async restore(rule: ApprovalRule): Promise<void> {
    if (await this.changeStatus.run(() => this.api.restore(rule.id))) {
      this.data.reload();
    }
  }
}

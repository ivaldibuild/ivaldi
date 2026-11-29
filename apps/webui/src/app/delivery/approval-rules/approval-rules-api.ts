import { inject, Service } from '@angular/core';
import { ApiClient } from '../../api/api-client';
import { ApprovalRule, Tier } from '../../api/models';

/** What an approval rule matches, and what approvers and requesters are shown. */
export interface ApprovalRuleFields {
  environment_tiers: Tier[];
  environment_ids: string[];
  reason: string;
  exempt_rollbacks: boolean;
}

/**
 * Approval rules: an Organization's or a Workspace's rule that Deployments to some Environments
 * wait for a person's approval.
 */
@Service()
export class ApprovalRulesApi {
  private readonly api = inject(ApiClient);

  /** The rules in effect in a Workspace: its Organization's and its own, oldest first. */
  list(workspaceId: string, includeArchived = false): Promise<ApprovalRule[]> {
    const query = new URLSearchParams({ workspace_id: workspaceId, limit: '100' });
    if (includeArchived) {
      query.set('include_archived', 'true');
    }
    return this.api.list(`/approval-rules?${query}`);
  }

  /** Creates a rule for the Workspace, or, without one, for every Workspace in the Organization. */
  create(workspaceId: string | null, fields: ApprovalRuleFields): Promise<ApprovalRule> {
    return this.api.send('POST', '/approval-rules', {
      ...fields,
      action: 'deployment.create',
      ...(workspaceId ? { workspace_id: workspaceId } : {}),
    });
  }

  update(id: string, fields: ApprovalRuleFields): Promise<ApprovalRule> {
    return this.api.send('PATCH', `/approval-rules/${id}`, fields);
  }

  archive(id: string): Promise<ApprovalRule> {
    return this.api.send('POST', `/approval-rules/${id}/archive`);
  }

  restore(id: string): Promise<ApprovalRule> {
    return this.api.send('POST', `/approval-rules/${id}/restore`);
  }
}

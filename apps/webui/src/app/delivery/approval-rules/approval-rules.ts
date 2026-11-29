import { ApprovalRule, Environment } from '../../api/models';
import { tierLabels } from '../pages/environments-page';

/** Whether an active rule makes Deployments to the Environment wait, as the control plane decides. */
export function appliesTo(rule: ApprovalRule, environment: Environment): boolean {
  if (rule.archived_at || (rule.workspace_id && rule.workspace_id !== environment.workspace_id)) {
    return false;
  }
  return (
    rule.environment_tiers.includes(environment.tier) ||
    rule.environment_ids.includes(environment.id)
  );
}

/** What a rule matches, in words, such as "Production Environments, and Staging EU". */
export function ruleMatches(rule: ApprovalRule, environmentName: (id: string) => string): string {
  const parts = [
    ...rule.environment_tiers.map((tier) => `${tierLabels[tier]} Environments`),
    ...rule.environment_ids.map(environmentName),
  ];
  return parts.length > 1 ? `${parts.slice(0, -1).join(', ')} and ${parts.at(-1)}` : parts.join('');
}

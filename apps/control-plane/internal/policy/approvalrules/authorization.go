package approvalrules

import (
	"context"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

// authorized asks the authorizer before each operation and passes its
// decision to next in the context. It implements the whole interface, so a
// new operation does not compile until it says how it is authorized.
//
// A rule is authorized at its level, on the level's IAM resource: the
// Organization, or the Workspace. Changing one needs policy.manage, which
// admins hold, so a Workspace admin cannot change its Organization's rules;
// reading needs policy.read. Agent Sessions are refused every change by
// policy's builtin.agent_session_administration rule.
type authorized struct {
	next  policy.ApprovalRuleService
	authz authorization.Authorizer
	rules policy.ApprovalRuleRepository
}

var _ policy.ApprovalRuleService = (*authorized)(nil)

func (a *authorized) require(ctx context.Context, actor identity.Actor, permission string, scope policy.RuleScope, action string, proposal any) (context.Context, error) {
	d, err := authorization.Require(ctx, a.authz, authorization.Request{
		Actor: actor, Permission: permission, OrganizationID: scope.OrganizationID,
		ResourceID: scope.ResourceID(), Action: action, Proposal: proposal,
	})
	if err != nil {
		return nil, err
	}
	return authorization.WithDecision(ctx, "", d), nil
}

// existing reads a rule, without authorizing, to learn its level.
func (a *authorized) existing(ctx context.Context, actor identity.Actor, organizationID, ruleID, permission, action string, proposal any) (context.Context, error) {
	rule, err := a.rules.GetApprovalRule(ctx, organizationID, ruleID)
	if err != nil {
		return nil, err
	}
	return a.require(ctx, actor, permission, rule.Scope(), action, proposal)
}

func (a *authorized) ListApprovalRules(ctx context.Context, actor identity.Actor, q policy.ListApprovalRulesQuery) (*pagination.Result[*policy.ApprovalRule], error) {
	if err := q.Scope().Validate(); err != nil {
		return nil, err
	}
	ctx, err := a.require(ctx, actor, policy.PermissionPolicyRead, q.Scope(), policy.ActionApprovalRuleList, nil)
	if err != nil {
		return nil, err
	}
	return a.next.ListApprovalRules(ctx, actor, q)
}

func (a *authorized) GetApprovalRule(ctx context.Context, actor identity.Actor, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	ctx, err := a.existing(ctx, actor, organizationID, ruleID, policy.PermissionPolicyRead, policy.ActionApprovalRuleRead, nil)
	if err != nil {
		return nil, err
	}
	return a.next.GetApprovalRule(ctx, actor, organizationID, ruleID)
}

func (a *authorized) CreateApprovalRule(ctx context.Context, actor identity.Actor, in policy.CreateApprovalRuleInput) (*policy.ApprovalRule, error) {
	if err := in.Scope.Validate(); err != nil {
		return nil, err
	}
	ctx, err := a.require(ctx, actor, policy.PermissionPolicyManage, in.Scope, policy.ActionApprovalRuleCreate, in)
	if err != nil {
		return nil, err
	}
	return a.next.CreateApprovalRule(ctx, actor, in)
}

func (a *authorized) UpdateApprovalRule(ctx context.Context, actor identity.Actor, in policy.UpdateApprovalRuleInput) (*policy.ApprovalRule, error) {
	ctx, err := a.existing(ctx, actor, in.OrganizationID, in.RuleID, policy.PermissionPolicyManage, policy.ActionApprovalRuleUpdate, in)
	if err != nil {
		return nil, err
	}
	return a.next.UpdateApprovalRule(ctx, actor, in)
}

func (a *authorized) ArchiveApprovalRule(ctx context.Context, actor identity.Actor, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	ctx, err := a.existing(ctx, actor, organizationID, ruleID, policy.PermissionPolicyManage, policy.ActionApprovalRuleArchive, nil)
	if err != nil {
		return nil, err
	}
	return a.next.ArchiveApprovalRule(ctx, actor, organizationID, ruleID)
}

func (a *authorized) RestoreApprovalRule(ctx context.Context, actor identity.Actor, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	ctx, err := a.existing(ctx, actor, organizationID, ruleID, policy.PermissionPolicyManage, policy.ActionApprovalRuleRestore, nil)
	if err != nil {
		return nil, err
	}
	return a.next.RestoreApprovalRule(ctx, actor, organizationID, ruleID)
}

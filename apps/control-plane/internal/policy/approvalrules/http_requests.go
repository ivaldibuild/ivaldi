package approvalrules

import (
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type ListApprovalRulesRequest struct {
	WorkspaceID     string `query:"workspace_id" doc:"The Workspace whose rules to list, with its Organization's; omit for the Organization's alone"`
	IncludeArchived bool   `query:"include_archived" doc:"Include archived rules"`
	Limit           int    `query:"limit" minimum:"1" maximum:"100" doc:"Most items to return"`
	SortOrder       string `query:"sort_order" enum:"asc,desc" doc:"Sort direction by when the rule was created; oldest first by default"`
	NextCursor      string `query:"next_cursor" doc:"Cursor from a previous page's next_cursor"`
	PreviousCursor  string `query:"previous_cursor" doc:"Cursor from a previous page's previous_cursor"`
}

func (r *ListApprovalRulesRequest) query(organizationID string) policy.ListApprovalRulesQuery {
	page := pagination.Query{Limit: r.Limit, SortOrder: r.SortOrder}
	if r.NextCursor != "" {
		page.NextCursor = &r.NextCursor
	}
	if r.PreviousCursor != "" {
		page.PreviousCursor = &r.PreviousCursor
	}
	return policy.ListApprovalRulesQuery{
		OrganizationID: organizationID, WorkspaceID: r.WorkspaceID, IncludeArchived: r.IncludeArchived, Page: page,
	}
}

type ApprovalRuleIDRequest struct {
	ApprovalRuleID string `path:"approval_rule_id" doc:"The approval rule"`
}

type CreateApprovalRuleRequest struct {
	Body struct {
		WorkspaceID      string   `json:"workspace_id,omitempty" required:"false" doc:"The Workspace the rule applies to; omit for a rule on every Workspace in the Organization"`
		Action           string   `json:"action" required:"true" enum:"deployment.create" doc:"What the rule makes wait for approval"`
		EnvironmentTiers []string `json:"environment_tiers,omitempty" required:"false" enum:"development,staging,production,other" doc:"The tiers of the Environments it matches"`
		EnvironmentIDs   []string `json:"environment_ids,omitempty" required:"false" maxItems:"100" doc:"The Environments it matches, in its Workspace or Organization"`
		Reason           string   `json:"reason,omitempty" required:"false" maxLength:"500" doc:"What approvers and requesters are shown, such as why the Environment needs a second person"`
		ExemptRollbacks  bool     `json:"exempt_rollbacks,omitempty" required:"false" doc:"Let a rollback to the Release the Target's current one replaced when it was rolled out start without approval, when it replays what that Release ran there. Moving forward again to a Release the Target backed out of still waits. Agent Sessions' Deployments still wait."`
	}
}

func (r *CreateApprovalRuleRequest) input(organizationID string) policy.CreateApprovalRuleInput {
	return policy.CreateApprovalRuleInput{
		Scope:  policy.RuleScope{OrganizationID: organizationID, WorkspaceID: r.Body.WorkspaceID},
		Action: policy.RuleAction(r.Body.Action), EnvironmentTiers: tiers(r.Body.EnvironmentTiers),
		EnvironmentIDs: r.Body.EnvironmentIDs, Reason: r.Body.Reason, ExemptRollbacks: r.Body.ExemptRollbacks,
	}
}

type UpdateApprovalRuleRequest struct {
	ApprovalRuleID string `path:"approval_rule_id" doc:"The approval rule"`
	Body           struct {
		EnvironmentTiers *[]string `json:"environment_tiers,omitempty" required:"false" enum:"development,staging,production,other" doc:"The tiers it matches, replacing the list"`
		EnvironmentIDs   *[]string `json:"environment_ids,omitempty" required:"false" maxItems:"100" doc:"The Environments it matches, replacing the list"`
		Reason           *string   `json:"reason,omitempty" required:"false" maxLength:"500" doc:"New reason; empty clears it"`
		ExemptRollbacks  *bool     `json:"exempt_rollbacks,omitempty" required:"false" doc:"Whether a rollback to the previous Release starts without approval"`
	}
}

func (r *UpdateApprovalRuleRequest) input(organizationID string) policy.UpdateApprovalRuleInput {
	in := policy.UpdateApprovalRuleInput{OrganizationID: organizationID, RuleID: r.ApprovalRuleID}
	if r.Body.EnvironmentTiers != nil {
		t := tiers(*r.Body.EnvironmentTiers)
		in.EnvironmentTiers = &t
	}
	in.EnvironmentIDs = r.Body.EnvironmentIDs
	in.Reason = r.Body.Reason
	in.ExemptRollbacks = r.Body.ExemptRollbacks
	return in
}

func tiers(in []string) []policy.EnvironmentTier {
	out := make([]policy.EnvironmentTier, len(in))
	for i, t := range in {
		out[i] = policy.EnvironmentTier(t)
	}
	return out
}

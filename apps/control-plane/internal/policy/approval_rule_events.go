package policy

// Events an ApprovalRule records. Each carries the rule's snapshot after the
// change.

// ApprovalRuleCreated is recorded when a rule is created.
type ApprovalRuleCreated struct {
	ApprovalRule ApprovalRuleSnapshot `json:"approval_rule"`
}

// ApprovalRuleUpdated is recorded when a rule's tiers, Environments, or
// reason change.
type ApprovalRuleUpdated struct {
	ApprovalRule ApprovalRuleSnapshot `json:"approval_rule"`
}

// ApprovalRuleArchived is recorded when a rule stops matching.
type ApprovalRuleArchived struct {
	ApprovalRule ApprovalRuleSnapshot `json:"approval_rule"`
}

// ApprovalRuleRestored is recorded when an archived rule matches again.
type ApprovalRuleRestored struct {
	ApprovalRule ApprovalRuleSnapshot `json:"approval_rule"`
}

func (ApprovalRuleCreated) EventName() string  { return "policy.v1.approval_rule.created" }
func (ApprovalRuleUpdated) EventName() string  { return "policy.v1.approval_rule.updated" }
func (ApprovalRuleArchived) EventName() string { return "policy.v1.approval_rule.archived" }
func (ApprovalRuleRestored) EventName() string { return "policy.v1.approval_rule.restored" }

package workitem

import "errors"

var (
	ErrInvalid         = errors.New("invalid input")
	ErrArchived        = errors.New("archived")
	ErrNotFound        = errors.New("not found")
	ErrInactiveTeam    = errors.New("the owning Team must be active in this Organization")
	ErrInvalidAssignee = errors.New("the assignee must be an active user or Agent in this Organization")
	ErrAgentAccess     = errors.New("the Agent needs work_item.read on this Project")
	ErrConflict        = errors.New("work item conflict")
	ErrCriterionMet    = errors.New("the acceptance criterion is already met")
)

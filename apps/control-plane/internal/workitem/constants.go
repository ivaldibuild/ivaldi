package workitem

// Work Items inherit permissions from their Project.
const (
	PermissionWorkItemRead   = "work_item.read"
	PermissionWorkItemCreate = "work_item.create"
	PermissionWorkItemManage = "work_item.manage"
)

// Actions identify the requested operation to policy.
const (
	ActionWorkItemRead               = "work_item.read"
	ActionWorkItemList               = "work_item.list"
	ActionWorkItemCreate             = "work_item.create"
	ActionWorkItemUpdate             = "work_item.update"
	ActionWorkItemChangeStatus       = "work_item.change_status"
	ActionWorkItemAssign             = "work_item.assign"
	ActionWorkItemArchive            = "work_item.archive"
	ActionWorkItemRestore            = "work_item.restore"
	ActionWorkItemAddCriterion       = "work_item.add_criterion"
	ActionWorkItemUpdateCriterion    = "work_item.update_criterion"
	ActionWorkItemMoveCriterion      = "work_item.move_criterion"
	ActionWorkItemRemoveCriterion    = "work_item.remove_criterion"
	ActionWorkItemProposeCriterion   = "work_item.propose_criterion"
	ActionWorkItemMarkCriterionMet   = "work_item.mark_criterion_met"
	ActionWorkItemMarkCriterionUnmet = "work_item.mark_criterion_unmet"
)

// Audit event types for changes to a Work Item.
const (
	EventWorkItemCreated           = "work_item.created"
	EventWorkItemUpdated           = "work_item.updated"
	EventWorkItemStatusChanged     = "work_item.status_changed"
	EventWorkItemAssigneeChanged   = "work_item.assignee_changed"
	EventWorkItemArchived          = "work_item.archived"
	EventWorkItemRestored          = "work_item.restored"
	EventWorkItemCriterionAdded    = "work_item.criterion_added"
	EventWorkItemCriterionUpdated  = "work_item.criterion_updated"
	EventWorkItemCriterionMoved    = "work_item.criterion_moved"
	EventWorkItemCriterionRemoved  = "work_item.criterion_removed"
	EventWorkItemCriterionProposed = "work_item.criterion_proposed"
	EventWorkItemCriterionMet      = "work_item.criterion_met"
	EventWorkItemCriterionUnmet    = "work_item.criterion_unmet"
)

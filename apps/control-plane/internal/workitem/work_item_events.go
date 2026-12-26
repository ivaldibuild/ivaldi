package workitem

// Each event carries the Work Item after the change. A criterion event
// names the affected criterion even when it has been removed.
type WorkItemCreated struct {
	WorkItem WorkItemSnapshot `json:"work_item"`
}

type WorkItemUpdated struct {
	WorkItem WorkItemSnapshot `json:"work_item"`
}

type WorkItemStatusChanged struct {
	WorkItem       WorkItemSnapshot `json:"work_item"`
	PreviousStatus Status           `json:"previous_status"`
}

type WorkItemAssigneeChanged struct {
	WorkItem                    WorkItemSnapshot `json:"work_item"`
	PreviousAssigneePrincipalID *string          `json:"previous_assignee_principal_id"`
}

type WorkItemArchived struct {
	WorkItem WorkItemSnapshot `json:"work_item"`
}

type WorkItemRestored struct {
	WorkItem WorkItemSnapshot `json:"work_item"`
}

type WorkItemCriterionAdded struct {
	WorkItem    WorkItemSnapshot `json:"work_item"`
	CriterionID string           `json:"criterion_id"`
}

type WorkItemCriterionUpdated struct {
	WorkItem    WorkItemSnapshot `json:"work_item"`
	CriterionID string           `json:"criterion_id"`
}

type WorkItemCriterionMoved struct {
	WorkItem    WorkItemSnapshot `json:"work_item"`
	CriterionID string           `json:"criterion_id"`
}

type WorkItemCriterionRemoved struct {
	WorkItem    WorkItemSnapshot `json:"work_item"`
	CriterionID string           `json:"criterion_id"`
}

type WorkItemCriterionProposed struct {
	WorkItem    WorkItemSnapshot `json:"work_item"`
	CriterionID string           `json:"criterion_id"`
}

type WorkItemCriterionMet struct {
	WorkItem    WorkItemSnapshot `json:"work_item"`
	CriterionID string           `json:"criterion_id"`
}

type WorkItemCriterionUnmet struct {
	WorkItem    WorkItemSnapshot `json:"work_item"`
	CriterionID string           `json:"criterion_id"`
}

func (WorkItemCreated) EventName() string          { return "workitem.v1.work_item.created" }
func (WorkItemUpdated) EventName() string          { return "workitem.v1.work_item.updated" }
func (WorkItemStatusChanged) EventName() string    { return "workitem.v1.work_item.status_changed" }
func (WorkItemAssigneeChanged) EventName() string  { return "workitem.v1.work_item.assignee_changed" }
func (WorkItemArchived) EventName() string         { return "workitem.v1.work_item.archived" }
func (WorkItemRestored) EventName() string         { return "workitem.v1.work_item.restored" }
func (WorkItemCriterionAdded) EventName() string   { return "workitem.v1.work_item.criterion_added" }
func (WorkItemCriterionUpdated) EventName() string { return "workitem.v1.work_item.criterion_updated" }
func (WorkItemCriterionMoved) EventName() string   { return "workitem.v1.work_item.criterion_moved" }
func (WorkItemCriterionRemoved) EventName() string { return "workitem.v1.work_item.criterion_removed" }
func (WorkItemCriterionProposed) EventName() string {
	return "workitem.v1.work_item.criterion_proposed"
}
func (WorkItemCriterionMet) EventName() string   { return "workitem.v1.work_item.criterion_met" }
func (WorkItemCriterionUnmet) EventName() string { return "workitem.v1.work_item.criterion_unmet" }

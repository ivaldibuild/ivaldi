package workitem

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
)

func TestSnapshotJSONKeys(t *testing.T) {
	for _, tt := range []struct {
		snapshot any
		keys     []string
	}{
		{WorkItemSnapshot{}, []string{"id", "organization_id", "workspace_id", "project_id", "number",
			"title", "description", "kind", "priority", "labels", "status", "started_at", "completed_at",
			"blocked_reason", "owner_team_id", "assignee_principal_id", "acceptance_criteria",
			"created_at", "updated_at", "archived_at"}},
		{AcceptanceCriterionSnapshot{}, []string{"id", "position", "description", "met", "evidence", "proposal", "created_at", "updated_at"}},
		{Evidence{}, []string{"kind", "reference", "met_by_principal_id", "met_at"}},
		{Proposal{}, []string{"kind", "reference", "session_id", "proposed_by_principal_id", "proposed_at"}},
	} {
		b, err := json.Marshal(tt.snapshot)
		require.NoError(t, err)
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(b, &fields))
		assert.ElementsMatch(t, tt.keys, slices.Collect(maps.Keys(fields)), "%T", tt.snapshot)
	}
}

func TestEventNames(t *testing.T) {
	for _, tt := range []struct {
		event  aggregate.Event
		action string
	}{
		{WorkItemCreated{}, "created"},
		{WorkItemUpdated{}, "updated"},
		{WorkItemStatusChanged{}, "status_changed"},
		{WorkItemAssigneeChanged{}, "assignee_changed"},
		{WorkItemArchived{}, "archived"},
		{WorkItemRestored{}, "restored"},
		{WorkItemCriterionAdded{}, "criterion_added"},
		{WorkItemCriterionUpdated{}, "criterion_updated"},
		{WorkItemCriterionRemoved{}, "criterion_removed"},
		{WorkItemCriterionMoved{}, "criterion_moved"},
		{WorkItemCriterionProposed{}, "criterion_proposed"},
		{WorkItemCriterionMet{}, "criterion_met"},
		{WorkItemCriterionUnmet{}, "criterion_unmet"},
	} {
		assert.Equal(t, "workitem.v1.work_item."+tt.action, tt.event.EventName())
	}
}

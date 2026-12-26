package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
)

func TestWorkItemConstraints(t *testing.T) {
	db := databasetest.New(t, FS)
	const item = `INSERT INTO work_item.work_items
		(id, organization_id, workspace_id, project_id, number, title, kind, priority, status, owner_team_id)
		VALUES (?, 'org', 'workspace', ?, 1, 'Search', 'task', 'none', 'open', 'team')`
	require.NoError(t, db.Exec(item, "one", "project").Error)
	require.NoError(t, db.Exec(item, "two", "other").Error)
	require.NoError(t, db.Exec("UPDATE work_item.work_items SET archived_at = now() WHERE id = 'one'").Error)
	err := db.Exec(item, "three", "project").Error
	constraint, _ := database.UniqueViolation(err)
	require.Equal(t, "uq_work_items_number", constraint, "archiving must not release the number")

	for _, status := range []string{"blocked", "in_progress", "done"} {
		err := db.Exec("UPDATE work_item.work_items SET status = ? WHERE id = 'two'", status).Error
		_, ok := database.CheckViolation(err)
		require.True(t, ok, "status %s without its reason or timestamp: %v", status, err)
	}

	const criterion = `INSERT INTO work_item.work_item_acceptance_criteria
		(id, organization_id, work_item_id, position, description) VALUES (?, ?, 'two', ?, 'Finds results')`
	err = db.Exec(criterion, "foreign", "another-org", 0).Error
	_, foreignKey := database.ForeignKeyViolation(err)
	require.True(t, foreignKey, "criterion in the wrong organization: %v", err)
	require.NoError(t, db.Exec(criterion, "a", "org", 0).Error)
	require.NoError(t, db.Exec(criterion, "b", "org", 1).Error)
	err = db.Exec(criterion, "c", "org", 1).Error
	constraint, _ = database.UniqueViolation(err)
	require.Equal(t, "uq_work_item_criteria_position", constraint)

	tx := db.Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Exec("UPDATE work_item.work_item_acceptance_criteria SET position = 1 WHERE id = 'a'").Error)
	require.NoError(t, tx.Exec("UPDATE work_item.work_item_acceptance_criteria SET position = 0 WHERE id = 'b'").Error)
	require.NoError(t, tx.Commit().Error)

	const update = "UPDATE work_item.work_item_acceptance_criteria SET "
	err = db.Exec(update + "met = true WHERE id = 'a'").Error
	constraint, _ = database.CheckViolation(err)
	require.Equal(t, "chk_work_item_criteria_evidence", constraint)
	// The domain can add evidence kinds without a schema migration.
	require.NoError(t, db.Exec(update+`met = true, evidence_kind = 'url', evidence_reference = 'https://example.org/check',
		met_by_principal_id = 'user', met_at = now() WHERE id = 'a'`).Error)
	err = db.Exec(update + "met = false WHERE id = 'a'").Error
	constraint, _ = database.CheckViolation(err)
	require.Equal(t, "chk_work_item_criteria_evidence", constraint)

	const proposal = `proposal_kind = 'note', proposal_reference = 'Tried it', proposal_session_id = 'session', proposed_by_principal_id = 'agent'`
	for _, set := range []string{proposal + " WHERE id = 'b'", proposal + ", proposed_at = now() WHERE id = 'a'"} {
		err = db.Exec(update + set).Error
		constraint, _ = database.CheckViolation(err)
		require.Equal(t, "chk_work_item_criteria_proposal", constraint, "a partial proposal, or one on a met criterion")
	}
	require.NoError(t, db.Exec(update+proposal+", proposed_at = now() WHERE id = 'b'").Error)
}

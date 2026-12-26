package postgres

import "github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"

type workItemMapper struct{}

type workItemRows struct {
	item     workItemEntity
	criteria []criterionEntity
}

func (workItemMapper) ToPersistence(item *workitem.WorkItem) workItemRows {
	s := item.Snapshot()
	rows := workItemRows{item: workItemEntity{
		ID:                  s.ID,
		OrganizationID:      s.OrganizationID,
		WorkspaceID:         s.WorkspaceID,
		ProjectID:           s.ProjectID,
		Number:              s.Number,
		Title:               s.Title,
		Description:         s.Description,
		Kind:                string(s.Kind),
		Priority:            string(s.Priority),
		Labels:              s.Labels,
		Status:              string(s.Status),
		StartedAt:           s.StartedAt,
		CompletedAt:         s.CompletedAt,
		BlockedReason:       s.BlockedReason,
		OwnerTeamID:         s.OwnerTeamID,
		AssigneePrincipalID: s.AssigneePrincipalID,
		CreatedAt:           s.CreatedAt,
		UpdatedAt:           s.UpdatedAt,
		ArchivedAt:          s.ArchivedAt,
	}}
	for _, c := range s.AcceptanceCriteria {
		row := criterionEntity{
			ID:             c.ID,
			OrganizationID: s.OrganizationID,
			WorkItemID:     s.ID,
			Position:       c.Position,
			Description:    c.Description,
			Met:            c.Met,
			CreatedAt:      c.CreatedAt,
			UpdatedAt:      c.UpdatedAt,
		}
		if e := c.Evidence; e != nil {
			row.EvidenceKind = new(string(e.Kind))
			row.EvidenceReference = &e.Reference
			row.MetByPrincipalID = &e.MetByPrincipalID
			row.MetAt = &e.MetAt
		}
		if p := c.Proposal; p != nil {
			row.ProposalKind = new(string(p.Kind))
			row.ProposalReference = &p.Reference
			row.ProposalSessionID = &p.SessionID
			row.ProposedByPrincipalID = &p.ProposedByPrincipalID
			row.ProposedAt = &p.ProposedAt
		}
		rows.criteria = append(rows.criteria, row)
	}
	return rows
}

// ToDomain expects criteria in position order. Passing stored IDs restores
// the aggregate without recording any new events.
func (workItemMapper) ToDomain(rows workItemRows) (*workitem.WorkItem, error) {
	criteria := make([]workitem.NewAcceptanceCriterionProps, len(rows.criteria))
	for i, c := range rows.criteria {
		criteria[i] = workitem.NewAcceptanceCriterionProps{
			ID:          &c.ID,
			Description: c.Description,
			CreatedAt:   utc(&c.CreatedAt),
			UpdatedAt:   utc(&c.UpdatedAt),
		}
		// chk_work_item_criteria_evidence requires all four fields when met.
		if c.Met {
			criteria[i].Evidence = &workitem.Evidence{
				Kind:             workitem.EvidenceKind(*c.EvidenceKind),
				Reference:        *c.EvidenceReference,
				MetByPrincipalID: *c.MetByPrincipalID,
				MetAt:            c.MetAt.UTC(),
			}
		}
		// chk_work_item_criteria_proposal sets all five fields or none.
		if c.ProposedAt != nil {
			criteria[i].Proposal = &workitem.Proposal{
				Kind:                  workitem.EvidenceKind(*c.ProposalKind),
				Reference:             *c.ProposalReference,
				SessionID:             *c.ProposalSessionID,
				ProposedByPrincipalID: *c.ProposedByPrincipalID,
				ProposedAt:            c.ProposedAt.UTC(),
			}
		}
	}
	e := rows.item
	return workitem.NewWorkItem(workitem.NewWorkItemProps{
		OrganizationID:      e.OrganizationID,
		WorkspaceID:         e.WorkspaceID,
		ProjectID:           e.ProjectID,
		Number:              e.Number,
		Title:               e.Title,
		Description:         e.Description,
		Kind:                workitem.Kind(e.Kind),
		Priority:            workitem.Priority(e.Priority),
		Labels:              e.Labels,
		Status:              workitem.Status(e.Status),
		StartedAt:           utc(e.StartedAt),
		CompletedAt:         utc(e.CompletedAt),
		BlockedReason:       e.BlockedReason,
		OwnerTeamID:         e.OwnerTeamID,
		AssigneePrincipalID: e.AssigneePrincipalID,
		AcceptanceCriteria:  criteria,
		CreatedAt:           utc(&e.CreatedAt),
		UpdatedAt:           utc(&e.UpdatedAt),
		ArchivedAt:          utc(e.ArchivedAt),
	}, &e.ID)
}

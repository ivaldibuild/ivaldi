package items

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

const org = "org_1"

type directory struct {
	principal iam.PrincipalSnapshot
	access    iam.Access
	query     iam.AccessQuery
}

func (d *directory) Get(_ context.Context, organizationID, principalID string) (iam.PrincipalSnapshot, error) {
	if organizationID != org || principalID != d.principal.ID {
		return iam.PrincipalSnapshot{}, iam.ErrNotFound
	}
	return d.principal, nil
}

func (d *directory) Access(_ context.Context, q iam.AccessQuery) (iam.Access, error) {
	d.query = q
	return d.access, nil
}

func TestAssigneeMustBeActiveAndAgentMustHoldReadOnProject(t *testing.T) {
	principal := id.New("prn")
	w, err := workitem.NewWorkItem(workitem.NewWorkItemProps{
		OrganizationID: org, WorkspaceID: "workspace", ProjectID: "project", Number: 1, Title: "Search",
		OwnerTeamID: "team", AssigneePrincipalID: &principal,
	}, nil)
	require.NoError(t, err)
	d := &directory{}
	s := service{principals: d, access: d}
	assert.ErrorIs(t, s.checkAssignee(t.Context(), w), workitem.ErrInvalidAssignee)
	d.principal = iam.PrincipalSnapshot{ID: principal, Kind: iam.PrincipalAgent, Status: iam.PrincipalSuspended}
	assert.ErrorIs(t, s.checkAssignee(t.Context(), w), workitem.ErrInvalidAssignee)
	d.principal.Kind = iam.PrincipalServiceAccount
	d.principal.Status = iam.PrincipalActive
	assert.ErrorIs(t, s.checkAssignee(t.Context(), w), workitem.ErrInvalidAssignee)
	d.principal.Kind = iam.PrincipalUser
	assert.NoError(t, s.checkAssignee(t.Context(), w))
	assert.Empty(t, d.query)

	d.principal.Kind = iam.PrincipalAgent
	d.access = iam.Access{OrganizationActive: true, PrincipalStatus: iam.PrincipalActive, ResourceFound: true}
	assert.ErrorIs(t, s.checkAssignee(t.Context(), w), workitem.ErrAgentAccess)
	d.access.RoleIDs = iam.BuiltInRoleIDsAllowing("work_item.read")
	assert.NoError(t, s.checkAssignee(t.Context(), w))
	assert.Equal(t, org, d.query.OrganizationID)
	assert.Equal(t, principal, d.query.PrincipalID)
	assert.Equal(t, w.ProjectID(), d.query.ResourceID)
	assert.NotZero(t, d.query.At)
}

type policy struct {
	request authorization.Request
	deny    bool
}

func (p *policy) Authorize(_ context.Context, req authorization.Request) (authorization.Decision, error) {
	p.request = req
	if p.deny {
		return authorization.Decision{Outcome: authorization.OutcomeDeny}, nil
	}
	return authorization.Decision{ID: "decision", Outcome: authorization.OutcomeAllow}, nil
}

type itemReader struct {
	workitem.WorkItemService
	item *workitem.WorkItem
}

func (r itemReader) GetWorkItem(context.Context, identity.Actor, string, string) (*workitem.WorkItem, error) {
	return r.item, nil
}

func TestDeniedCallsStopAtProjectAuthorization(t *testing.T) {
	w, err := workitem.NewWorkItem(workitem.NewWorkItemProps{
		OrganizationID: org, WorkspaceID: "workspace", ProjectID: "project", Number: 1, Title: "Search", OwnerTeamID: "team",
	}, nil)
	require.NoError(t, err)
	p := &policy{deny: true}
	s := authorized{next: itemReader{item: w}, authz: p}
	user := identity.Actor{Kind: identity.ActorUser, PrincipalID: id.New("prn")}
	check := func(err error, permission string) {
		t.Helper()
		require.ErrorIs(t, err, authorization.ErrDenied)
		assert.Equal(t, org, p.request.OrganizationID)
		assert.Equal(t, user, p.request.Actor)
		assert.Equal(t, w.ProjectID(), p.request.ResourceID)
		assert.Equal(t, permission, p.request.Permission)
		p.request = authorization.Request{}
	}
	_, err = s.CreateWorkItem(t.Context(), user, workitem.CreateWorkItemInput{OrganizationID: org, ProjectID: w.ProjectID()})
	check(err, "work_item.create")
	got, err := s.GetWorkItem(t.Context(), user, org, w.ID())
	assert.Nil(t, got)
	check(err, "work_item.read")
	_, err = s.GetWorkItemByNumber(t.Context(), user, org, w.ProjectID(), 1)
	check(err, "work_item.read")
	_, err = s.ListWorkItems(t.Context(), user, workitem.ListWorkItemsQuery{OrganizationID: org, ProjectID: w.ProjectID()})
	check(err, "work_item.read")
	_, err = s.ListWorkItems(t.Context(), user, workitem.ListWorkItemsQuery{OrganizationID: org})
	assert.ErrorIs(t, err, workitem.ErrInvalid)
	_, err = s.Assign(t.Context(), user, org, w.ID(), nil)
	check(err, "work_item.manage")
	_, err = s.RemoveCriterion(t.Context(), user, org, w.ID(), "criterion")
	check(err, "work_item.manage")

	p.deny = false
	session := identity.Actor{Kind: identity.ActorAgentSession, PrincipalID: id.New("prn")}
	_, err = s.ChangeStatus(t.Context(), session, org, w.ID(), workitem.StatusDone, "")
	assert.ErrorIs(t, err, authorization.ErrDenied)
	_, err = s.MarkCriterionMet(t.Context(), session, org, w.ID(), "criterion", workitem.EvidenceNote, "verified")
	assert.ErrorIs(t, err, authorization.ErrDenied)
	_, err = s.ProposeCriterionMet(t.Context(), user, org, w.ID(), "criterion", workitem.EvidenceNote, "verified")
	assert.ErrorIs(t, err, authorization.ErrDenied)
}

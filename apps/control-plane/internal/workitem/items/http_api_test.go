package items

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/team"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem/migrations"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
	"github.com/ivaldibuild/ivaldi/pkg/events"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

type auditLog struct {
	records []audit.Event
	err     error
}

func (l *auditLog) Record(_ context.Context, e audit.Event) error {
	l.records = append(l.records, e)
	return l.err
}

type outboxLog []events.Envelope

func (l *outboxLog) Record(_ context.Context, e ...events.Envelope) error {
	*l = append(*l, e...)
	return nil
}

type fixture struct {
	directory
	policy
	project      *workspace.Project
	teamArchived bool
	lookup       *workitem.Lookup
	user         string
	server       *api.Server
	audit        auditLog
	outbox       outboxLog
}

func (f *fixture) LookupProject(_ context.Context, organizationID, projectID string) (*workspace.Project, error) {
	if organizationID != org || projectID != f.project.ID() {
		return nil, workspace.ErrNotFound
	}
	return f.project, nil
}

func (f *fixture) IsActiveTeam(_ context.Context, organizationID, teamID string) (bool, error) {
	return organizationID == org && teamID == "team" && !f.teamArchived, nil
}

func (f *fixture) Verify(_ context.Context, token string) (*identity.Claims, error) {
	if token != "user" {
		return nil, identity.ErrInvalidToken
	}
	return &identity.Claims{Subject: f.user, Kind: identity.ActorUser, OrganizationID: org}, nil
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := databasetest.New(t, migrations.FS)
	repo := postgres.NewWorkItemRepository(db)
	project, err := workspace.NewProject(workspace.NewProjectProps{
		OrganizationID: org, WorkspaceID: "workspace", OwnerTeamID: "team", DisplayName: "Search", Slug: "search",
	}, nil)
	require.NoError(t, err)
	f := &fixture{project: project, lookup: workitem.NewLookup(repo), user: id.New("prn")}
	f.principal = iam.PrincipalSnapshot{ID: id.New("prn"), Kind: iam.PrincipalAgent, Status: iam.PrincipalActive}
	f.access = iam.Access{OrganizationActive: true, PrincipalStatus: iam.PrincipalActive, ResourceFound: true}
	svc, err := NewService(
		WithWorkItemRepo(repo), WithProjects(f), WithTeams(f), WithPrincipals(f), WithAccessRepo(f),
		WithAuthorizer(f), WithTransactor(database.NewTransactor(db)), WithAuditRecorder(&f.audit), WithOutboxRecorder(&f.outbox),
	)
	require.NoError(t, err)
	f.server, err = api.New(&config.Config{Port: new(int), ExternalURL: "https://ivaldi.example.com"}, "test", logging.Nop(),
		api.WithRoutes(NewController(svc)), api.WithVerifier(f))
	require.NoError(t, err)
	return f
}

func (f *fixture) call(t *testing.T, method, path, body string, status int) []byte {
	t.Helper()
	req := httptest.NewRequest(method, api.BasePath+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if status != 401 {
		req.Header.Set("Authorization", "Bearer user")
	}
	rec := httptest.NewRecorder()
	f.request = authorization.Request{}
	f.server.Handler().ServeHTTP(rec, req)
	require.Equal(t, status, rec.Code, "%s %s: %s", method, path, rec.Body.String())
	if status < 300 {
		permission := "work_item.manage"
		if method == "GET" {
			permission = "work_item.read"
		} else if status == 201 {
			permission = "work_item.create"
		}
		assert.Equal(t, permission, f.request.Permission)
		assert.Equal(t, org, f.request.OrganizationID)
		assert.Equal(t, f.project.ID(), f.request.ResourceID)
		assert.Equal(t, f.user, f.request.Actor.PrincipalID)
	}
	return rec.Body.Bytes()
}

func (f *fixture) item(t *testing.T, method, path, body string) workitem.WorkItemSnapshot {
	t.Helper()
	status := 200
	if method == "POST" && strings.HasSuffix(path, "/work-items") {
		status = 201
	}
	var result WorkItemResponse
	require.NoError(t, json.Unmarshal(f.call(t, method, path, body, status), &result.Body))
	require.NotEmpty(t, result.Body.Data.ID)
	return result.Body.Data
}

func TestWorkItemHTTP(t *testing.T) {
	f := newFixture(t)
	collection := "/projects/" + f.project.ID() + "/work-items"
	f.call(t, "GET", collection, "", 401)
	f.deny = true
	f.call(t, "POST", collection, `{"title":"Search"}`, 403)
	f.deny = false
	assignee := `{"assignee_principal_id":"` + f.principal.ID + `"}`
	f.call(t, "POST", collection, `{"title":"Search","assignee_principal_id":"`+f.principal.ID+`"}`, 422)
	require.Empty(t, f.audit.records)
	w := f.item(t, "POST", collection, `{"title":"Search","labels":["ui"],"acceptance_criteria":["Results appear"]}`)
	assert.Equal(t, int64(1), w.Number)
	assert.Equal(t, "workspace", w.WorkspaceID)
	assert.Equal(t, "team", w.OwnerTeamID)
	assert.Equal(t, workitem.StatusOpen, w.Status)
	require.Len(t, w.AcceptanceCriteria, 1)
	require.Len(t, f.audit.records, 1)
	assert.Equal(t, "decision", f.audit.records[0].DecisionID)
	assert.Equal(t, w.ID, f.audit.records[0].ResourceID)
	assert.Equal(t, f.user, f.audit.records[0].Actor.PrincipalID)
	require.Len(t, f.outbox, 1)
	assert.Equal(t, w.ID, f.outbox[0].AggregateID)

	path := "/work-items/" + w.ID
	assert.Equal(t, w.ID, f.item(t, "GET", collection+"/1", "").ID)
	assert.Equal(t, w.ID, f.item(t, "GET", path, "").ID)
	f.call(t, "GET", collection+"/2", "", 404)
	f.call(t, "PATCH", path, `{"owner_team_id":"absent"}`, 422)
	w = f.item(t, "PATCH", path, `{"priority":"high","labels":[]}`)
	assert.Empty(t, w.Labels)
	assert.Equal(t, workitem.PriorityHigh, w.Priority)
	assert.Equal(t, "Search", w.Title)
	assert.NotNil(t, f.audit.records[1].Before)
	assert.NotNil(t, f.audit.records[1].After)
	f.call(t, "PUT", path+"/assignee", assignee, 422)
	assert.Nil(t, f.item(t, "GET", path, "").AssigneePrincipalID)
	f.access.RoleIDs = iam.BuiltInRoleIDsAllowing("work_item.read")
	w = f.item(t, "PUT", path+"/assignee", assignee)
	assert.Equal(t, &f.principal.ID, w.AssigneePrincipalID)
	f.call(t, "PUT", path+"/status", `{"status":"blocked"}`, 422)
	w = f.item(t, "PUT", path+"/status", `{"status":"blocked","blocked_reason":"Awaiting design"}`)
	assert.Equal(t, new("Awaiting design"), w.BlockedReason)
	var list WorkItemListResponse
	require.NoError(t, json.Unmarshal(f.call(t, "GET", collection+"?status=blocked&owner_team_id=team&assignee_principal_id="+f.principal.ID, "", 200), &list.Body))
	require.Len(t, list.Body.Data.Items, 1)
	assert.Equal(t, w.ID, list.Body.Data.Items[0].ID)
	assert.Nil(t, f.item(t, "DELETE", path+"/assignee", "").AssigneePrincipalID)

	criteria := path + "/criteria"
	w = f.item(t, "POST", criteria, `{"description":"No results"}`)
	require.Len(t, w.AcceptanceCriteria, 2)
	second := w.AcceptanceCriteria[1].ID
	criterion := criteria + "/" + second
	w = f.item(t, "PUT", criterion, `{"description":"Show empty state"}`)
	assert.Equal(t, "Show empty state", w.AcceptanceCriteria[1].Description)
	w = f.item(t, "PUT", criterion+"/position", `{"position":0}`)
	assert.Equal(t, second, w.AcceptanceCriteria[0].ID)
	f.call(t, "PUT", criterion+"/met", `{"kind":"check"}`, 422)
	w = f.item(t, "PUT", criterion+"/met", `{"kind":"check","reference":"check-1"}`)
	require.True(t, w.AcceptanceCriteria[0].Met)
	e := w.AcceptanceCriteria[0].Evidence
	require.NotNil(t, e)
	assert.Equal(t, "check-1", e.Reference)
	assert.Equal(t, f.user, e.MetByPrincipalID)
	assert.NotZero(t, e.MetAt)
	w = f.item(t, "DELETE", criterion+"/met", "")
	assert.False(t, w.AcceptanceCriteria[0].Met)
	assert.Nil(t, w.AcceptanceCriteria[0].Evidence)
	w = f.item(t, "DELETE", criterion, "")
	require.Len(t, w.AcceptanceCriteria, 1)
	assert.Equal(t, "Results appear", w.AcceptanceCriteria[0].Description)
	assert.Len(t, f.outbox, len(f.audit.records))
}

func TestArchiveDependenciesAndRestore(t *testing.T) {
	f := newFixture(t)
	collection := "/projects/" + f.project.ID() + "/work-items"
	w := f.item(t, "POST", collection, `{"title":"Search"}`)
	path := "/work-items/" + w.ID
	owned := func() error { return team.CheckOwned(t.Context(), []team.Owner{f.lookup}, org, "team") }
	dependents := func() error {
		return workspace.CheckDependents(t.Context(), []workspace.Dependent{f.lookup}, workspace.ArchiveTarget{OrganizationID: org, ProjectID: f.project.ID()})
	}
	assert.ErrorIs(t, owned(), team.ErrOwnsWork)
	assert.ErrorIs(t, dependents(), workspace.ErrHasDependents)
	f.item(t, "PUT", path+"/status", `{"status":"done"}`)
	assert.NoError(t, owned())
	assert.ErrorIs(t, dependents(), workspace.ErrHasDependents)
	f.teamArchived = true
	f.call(t, "PUT", path+"/status", `{"status":"open"}`, 422)
	f.teamArchived = false
	f.item(t, "PUT", path+"/status", `{"status":"ready"}`)
	assert.ErrorIs(t, owned(), team.ErrOwnsWork)
	f.item(t, "POST", path+"/archive", "")
	assert.NoError(t, owned())
	assert.NoError(t, dependents())
	f.call(t, "PATCH", path, `{"title":"Archived"}`, 409)
	var list WorkItemListResponse
	require.NoError(t, json.Unmarshal(f.call(t, "GET", collection, "", 200), &list.Body))
	assert.Empty(t, list.Body.Data.Items)
	require.NoError(t, json.Unmarshal(f.call(t, "GET", collection+"?include_archived=true", "", 200), &list.Body))
	require.Len(t, list.Body.Data.Items, 1)
	f.project.Archive()
	f.call(t, "POST", path+"/restore", "", 409)
	f.project.Restore()
	f.teamArchived = true
	f.call(t, "POST", path+"/restore", "", 422)
	f.teamArchived = false
	f.item(t, "POST", path+"/restore", "")
	assert.ErrorIs(t, owned(), team.ErrOwnsWork)
	assert.ErrorIs(t, dependents(), workspace.ErrHasDependents)

	f.audit.err = errors.New("audit unavailable")
	f.call(t, "PATCH", path, `{"title":"Must roll back"}`, 500)
	stored, err := f.lookup.LookupWorkItem(t.Context(), org, w.ID)
	require.NoError(t, err)
	assert.Equal(t, "Search", stored.Title())
}

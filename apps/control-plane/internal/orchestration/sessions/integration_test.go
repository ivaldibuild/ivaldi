package sessions_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	auditm "github.com/ivaldibuild/ivaldi-control-plane/internal/audit/migrations"
	auditpg "github.com/ivaldibuild/ivaldi-control-plane/internal/audit/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/authorizer"
	iamm "github.com/ivaldibuild/ivaldi-control-plane/internal/iam/migrations"
	iampg "github.com/ivaldibuild/ivaldi-control-plane/internal/iam/postgres"
	identities "github.com/ivaldibuild/ivaldi-control-plane/internal/iam/sessions"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/token"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/migrations"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/sessions"
	outboxm "github.com/ivaldibuild/ivaldi-control-plane/internal/outbox/migrations"
	outboxpg "github.com/ivaldibuild/ivaldi-control-plane/internal/outbox/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	runnerm "github.com/ivaldibuild/ivaldi-control-plane/internal/runner/migrations"
	runnerpg "github.com/ivaldibuild/ivaldi-control-plane/internal/runner/postgres"
	vcpg "github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	itemm "github.com/ivaldibuild/ivaldi-control-plane/internal/workitem/migrations"
	itempg "github.com/ivaldibuild/ivaldi-control-plane/internal/workitem/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace/workspacetest"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

type verifier struct{ user, org string }

func (v verifier) Verify(_ context.Context, bearer string) (*identity.Claims, error) {
	if bearer != "user" {
		return nil, identity.ErrInvalidToken
	}
	return &identity.Claims{Subject: v.user, Kind: identity.ActorUser, OrganizationID: v.org}, nil
}

type projectLookup struct{ project *workspace.Project }

func (p projectLookup) LookupProject(_ context.Context, org, project string) (*workspace.Project, error) {
	if org != p.project.OrganizationID() || project != p.project.ID() {
		return nil, workspace.ErrNotFound
	}
	return p.project, nil
}

func TestSessionLifecycle(t *testing.T) {
	ctx := t.Context()
	db := databasetest.New(t, iamm.FS, migrations.FS, itemm.FS, runnerm.FS, auditm.FS, outboxm.FS)
	org := must(iam.NewOrganization(iam.NewOrganizationProps{Slug: "org", DisplayName: "Org"}, nil))
	require.NoError(t, iampg.NewOrganizationRepository(db).Write(ctx, org))
	account := must(iam.NewAccount(iam.NewAccountProps{Email: "ada@example.com", DisplayName: "Ada"}, nil))
	require.NoError(t, iampg.NewAccountRepository(db).Write(ctx, account))
	principal := func(name string) iam.PrincipalProps {
		return iam.PrincipalProps{OrganizationID: org.ID(), DisplayName: name}
	}
	user := must(iam.NewUser(iam.NewUserProps{PrincipalProps: principal("Ada"), AccountID: account.ID()}, nil))
	require.NoError(t, iampg.NewUserRepository(db).Write(ctx, user))
	agent := must(iam.NewAgent(iam.NewAgentProps{PrincipalProps: principal("Builder"), Slug: "builder"}, nil))
	require.NoError(t, iampg.NewAgentRepository(db).Write(ctx, agent))
	configs := postgres.NewAgentConfigRepository(db)
	cfg := must(o.NewAgentConfig(o.NewAgentConfigProps{OrganizationID: org.ID(), AgentID: agent.ID(), SystemPrompt: "Build", RunConfig: o.RunConfig{Model: "example", Tools: []string{"read"}, MaxTurns: 5, MaxCost: 1.2, ModelCredential: "model-key"}}))
	require.NoError(t, configs.Upsert(ctx, cfg))
	project := must(workspace.NewProject(workspace.NewProjectProps{OrganizationID: org.ID(), WorkspaceID: id.New("wsp"), Slug: "test", DisplayName: "Test", CreatedByPrincipalID: user.ID(), OwnerTeamID: id.New("tem")}, nil))
	resources := iampg.NewResourceRegistrar(db)
	require.NoError(t, resources.RegisterResource(ctx, iam.Resource{ID: project.ID(), OrganizationID: org.ID(), Type: iam.ResourceProject}))
	grant := func(principal, role string) {
		roleID, _ := iam.BuiltInRoleID(role)
		g := must(iam.NewGrant(iam.NewGrantProps{OrganizationID: org.ID(), PrincipalID: &principal, ResourceID: project.ID(), RoleID: roleID, GrantedByPrincipalID: user.ID()}, nil))
		require.NoError(t, iampg.NewGrantRepository(db).Write(ctx, g))
	}
	grant(user.ID(), iam.RoleAdmin)
	items := itempg.NewWorkItemRepository(db)
	item := must(workitem.NewWorkItem(workitem.NewWorkItemProps{OrganizationID: org.ID(), WorkspaceID: project.WorkspaceID(), ProjectID: project.ID(), OwnerTeamID: project.OwnerTeamID(), Title: "Fix the build", Number: 1}, nil))
	require.NoError(t, items.CreateWorkItem(ctx, item))
	pools := runnerpg.NewWorkerPoolRepository(db)
	pool := must(runner.NewWorkerPool(runner.CreateWorkerPoolInput{OrganizationID: org.ID(), DisplayName: "Pool", SandboxProvider: "boat"}))
	require.NoError(t, pools.CreateWorkerPool(ctx, pool))
	workers := iampg.NewWorkloadRepository(db)
	worker := must(iam.NewWorkload(iam.NewWorkloadProps{PrincipalProps: principal("Worker"), Component: iam.ComponentWorker, Pool: pool.ID()}, nil))
	require.NoError(t, workers.Write(ctx, worker))
	inbox := runnerpg.NewInboxStore(db)
	recipient := runner.Recipient{OrganizationID: org.ID(), PrincipalID: worker.ID()}
	store := postgres.NewSessionStore(db)
	defs := workspace.NewDefinitions()
	require.NoError(t, o.RegisterSettings(defs, pools))
	require.NoError(t, o.RegisterProfileSetting(defs, store))
	settings := workspacetest.NewStore()
	scope := workspace.ProjectScope(org.ID(), project.WorkspaceID(), project.ID())
	set := func(key, value string) {
		raw := must(json.Marshal(value))
		def := must(defs.ForScope(scope, key))
		require.NoError(t, def.ValidateValue(ctx, scope, raw))
		require.NoError(t, settings.InsertSetting(ctx, must(workspace.NewSetting(workspace.NewSettingProps{Scope: scope, Key: key, Value: raw}))))
	}
	set(o.SettingWorkerPool, pool.ID())
	access := iampg.NewAccessRepository(db)
	repo := iampg.NewAgentSessionRepository(db)
	authz := must(authorizer.New(authorizer.WithAccessRepo(access), authorizer.WithAgentSessions(repo), authorizer.WithResourceAncestry(iampg.NewResourceRepository(db)), authorizer.WithPlatformWorkloads(workers), authorizer.WithLogger(logging.Nop())))
	writer := change.Writer{Tx: database.NewTransactor(db), Outbox: outboxpg.NewRepository(db), Audit: auditpg.NewRecorder(db)}
	issuer := must(token.NewIssuer(must(token.NewEphemeralKeyRing()), "https://example.com", 15*time.Minute))
	svc := must(sessions.NewService(sessions.Dependencies{Store: store, Items: items, Projects: projectLookup{project}, Sources: vcpg.NewSourceRepository(db),
		Settings: must(workspace.NewSettingResolver(settings, defs, settings)), Configs: configs, Access: access, Identities: must(identities.NewService(repo, issuer, "https://example.com", nil, writer)),
		Pools: pools, Workers: workers, Principals: iampg.NewPrincipalReader(db), Inbox: inbox, HeartbeatInterval: time.Minute, Authorizer: authz, Writer: writer}))
	port := 0
	server := must(api.New(&config.Config{Port: &port, ExternalURL: "https://example.com"}, "test", logging.NewMockLogger(), api.WithRoutes(sessions.NewController(svc)), api.WithVerifier(verifier{user.ID(), org.ID()})))
	call := func(method, path, body string, code int) json.RawMessage {
		t.Helper()
		req := httptest.NewRequest(method, api.BasePath+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer user")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		require.Equal(t, code, rec.Code, "%s %s: %s", method, path, rec.Body.String())
		var out struct {
			Data json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.Data
	}
	profiles := "/projects/" + project.ID() + "/sandbox-profiles"
	var p o.SandboxProfile
	require.NoError(t, json.Unmarshal(call("POST", profiles, `{"name":"Go","base":"snapshot","egress":["example.com"]}`, 201), &p))
	require.Equal(t, "4h0m0s", p.MaxDuration)
	path := "/sandbox-profiles/" + p.ID
	set(o.SettingDefaultSandboxProfile, p.ID)
	call("PATCH", path, `{"max_duration":"25h"}`, 422)
	call("PATCH", path, `{"max_duration":"2h","setup":["make"],"egress":[]}`, 200)
	// Empty and equivalent updates leave the stored timestamp and audit trail alone.
	beforePatch := call("GET", path, "", 200)
	for _, patch := range []string{`{}`, `{"name":" Go ","base":"snapshot","resources":{},"max_duration":"120m","setup":["make"],"egress":[]}`} {
		require.JSONEq(t, string(beforePatch), string(call("PATCH", path, patch, 200)))
	}
	require.JSONEq(t, string(beforePatch), string(call("GET", path, "", 200)))
	var updates int64
	require.NoError(t, db.Table("audit.records").Where("resource_id=? AND type='sandbox_profile.updated'", p.ID).Count(&updates).Error)
	require.Equal(t, int64(1), updates)
	require.Contains(t, string(call("GET", profiles, "", 200)), p.ID)
	start := "/work-items/" + item.ID() + "/sessions"
	input := `{"agent_id":"` + agent.ID() + `","instructions":"Fix","mode":"plan_first"}`
	call("POST", start, input, 422)
	grant(agent.ID(), iam.RoleViewer)
	checkRollback := func() {
		t.Helper()
		call("POST", start, input, 409)
		for _, table := range []string{"orchestration.sessions", "orchestration.session_events", "iam.agent_sessions", "outbox.events", "runner.runner_messages"} {
			var n int64
			require.NoError(t, db.Table(table).Count(&n).Error)
			require.Zero(t, n, table)
		}
		require.Equal(t, workitem.StatusOpen, must(items.GetWorkItem(ctx, org.ID(), item.ID())).Status())
	}
	checkRollback()
	heartbeat := runner.Heartbeat{WorkerVersion: "1", Contracts: map[string][]int32{o.WorkAvailable: {2}}}
	require.NoError(t, inbox.RecordHeartbeat(ctx, recipient, heartbeat))
	checkRollback()
	heartbeat.Contracts[o.WorkAvailable] = []int32{1}
	heartbeat.FreeSlots = new(int32)
	require.NoError(t, inbox.RecordHeartbeat(ctx, recipient, heartbeat))
	checkRollback()
	*heartbeat.FreeSlots = 1
	require.NoError(t, inbox.RecordHeartbeat(ctx, recipient, heartbeat))
	require.NoError(t, db.Exec("UPDATE runner.inboxes SET heartbeat_at=now()-interval '10 minutes'").Error)
	checkRollback()
	require.NoError(t, inbox.RecordHeartbeat(ctx, recipient, heartbeat))
	var run o.Session
	require.NoError(t, json.Unmarshal(call("POST", start, input, 201), &run))
	require.Equal(t, o.Queued, run.Status)
	require.Equal(t, "ivaldi/"+run.ID+"/fix-the-build", run.Branch)
	require.Equal(t, "example", run.Model)
	require.Equal(t, workitem.StatusInProgress, must(items.GetWorkItem(ctx, org.ID(), item.ID())).Status())
	_, err := svc.Start(ctx, identity.Caller{OrganizationID: org.ID(), Actor: identity.Actor{Kind: identity.ActorAgentSession, PrincipalID: run.PrincipalID, SessionID: run.ID}}, item.ID(), o.StartSessionInput{AgentID: agent.ID()})
	require.ErrorIs(t, err, authorization.ErrDenied)
	sessionIdentity := must(repo.Get(ctx, org.ID(), run.PrincipalID))
	require.Equal(t, []string{project.ID()}, sessionIdentity.ScopeResourceIDs())
	require.WithinDuration(t, run.CreatedAt.Add(26*time.Hour), sessionIdentity.ExpiresAt(), time.Millisecond)
	messages := must(inbox.Read(ctx, recipient, 0))
	require.Len(t, messages, 1)
	require.Equal(t, o.WorkAvailable, messages[0].Type)
	require.JSONEq(t, `{"session_id":"`+run.ID+`"}`, string(messages[0].Body))
	call("PATCH", path, `{"base":"changed"}`, 200)
	stored := must(store.Session(ctx, org.ID(), run.ID, false))
	require.Equal(t, "snapshot", stored.SandboxProfile.Base)
	require.Equal(t, []string{"make"}, stored.SandboxProfile.Setup)
	require.Empty(t, stored.SandboxProfile.Egress)
	require.Equal(t, cfg.Snapshot().RunConfig, stored.AgentConfig.RunConfig)
	_, err = store.Session(ctx, "other", run.ID, false)
	require.ErrorIs(t, err, o.ErrNotFound)
	require.Contains(t, string(call("GET", start, "", 200)), run.ID)
	require.Contains(t, string(call("GET", "/projects/"+project.ID()+"/sessions", "", 200)), run.ID)
	session := "/sessions/" + run.ID
	call("GET", session, "", 200)
	call("POST", session+"/messages", `{"message":"`+strings.Repeat("x", 65536)+`"}`, 422)
	// Start reading before the steer exists. A buffered replay after the
	// handler returns cannot satisfy this client.
	live := httptest.NewServer(server.Handler())
	defer live.Close()
	streamCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request := must(http.NewRequestWithContext(streamCtx, "GET", live.URL+api.BasePath+session+"/events?stream=true", nil))
	request.Header.Set("Authorization", "Bearer user")
	stream := must(live.Client().Do(request))
	defer stream.Body.Close()
	reader := bufio.NewReader(stream.Body)
	readEvent := func() string {
		t.Helper()
		var data strings.Builder
		for {
			line, err := reader.ReadString('\n')
			require.NoError(t, err)
			if line == "\n" {
				return data.String()
			}
			data.WriteString(line)
		}
	}
	require.Contains(t, readEvent(), "id: 1\nevent: status_changed")
	call("POST", session+"/messages", `{"message":"Run tests"}`, 200)
	require.Contains(t, readEvent(), "id: 2\nevent: steer")
	call("POST", session+"/stop", "", 200)
	require.Contains(t, readEvent(), "id: 3\nevent: status_changed")
	cancel()
	call("POST", session+"/stop", "", 200)
	call("POST", session+"/messages", `{"message":"too late"}`, 409)
	require.True(t, must(repo.Get(ctx, org.ID(), run.PrincipalID)).Revoked())
	var log []o.SessionEvent
	require.NoError(t, json.Unmarshal(call("GET", session+"/events?after=1", "", 200), &log))
	require.Len(t, log, 2)
	require.Equal(t, "steer", log[0].Kind)
	require.Equal(t, int64(3), log[1].Sequence)
	require.Contains(t, string(log[1].Body), "cancelled")
	req := httptest.NewRequest("GET", api.BasePath+session+"/events?stream=true&limit=1", nil)
	req.Header.Set("Authorization", "Bearer user")
	req.Header.Set("Last-Event-ID", "1")
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
	require.NotContains(t, rec.Body.String(), "id: 1\n")
	require.Contains(t, rec.Body.String(), "id: 2\nevent: steer\n")
	require.Contains(t, rec.Body.String(), "id: 3\nevent: status_changed\n")
	require.True(t, rec.Flushed)
	req.Header.Set("Last-Event-ID", "3")
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)
	checkArchivedAt := func(archived bool) {
		t.Helper()
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(call("GET", path, "", 200), &fields))
		require.Contains(t, fields, "archived_at")
		if archived {
			var at time.Time
			require.NoError(t, json.Unmarshal(fields["archived_at"], &at))
			require.False(t, at.IsZero())
		} else {
			require.JSONEq(t, "null", string(fields["archived_at"]))
		}
	}
	checkArchivedAt(false)
	call("POST", path+"/archive", "", 200)
	checkArchivedAt(true)
	require.NotContains(t, string(call("GET", profiles, "", 200)), p.ID)
	call("POST", start, input, 409)
	call("POST", path+"/restore", "", 200)
	checkArchivedAt(false)

	t.Run("an Agent without saved configuration uses Session defaults", func(t *testing.T) {
		unconfigured := must(iam.NewAgent(iam.NewAgentProps{PrincipalProps: principal("Tester"), Slug: "tester"}, nil))
		require.NoError(t, iampg.NewAgentRepository(db).Write(ctx, unconfigured))
		grant(unconfigured.ID(), iam.RoleViewer)
		var queued o.Session
		require.NoError(t, json.Unmarshal(call("POST", start, `{"agent_id":"`+unconfigured.ID()+`"}`, 201), &queued))
		snapshot := must(store.Session(ctx, org.ID(), queued.ID, false)).AgentConfig
		require.Equal(t, unconfigured.ID(), snapshot.AgentID)
		require.Equal(t, org.ID(), snapshot.OrganizationID)
		require.Empty(t, snapshot.SystemPrompt)
		require.Equal(t, o.RunConfig{Harness: "opencode", Tools: []string{}}, snapshot.RunConfig)
		_, err := configs.Get(ctx, org.ID(), unconfigured.ID())
		require.ErrorIs(t, err, o.ErrNotFound)
		call("POST", "/sessions/"+queued.ID+"/stop", "", 200)
	})

	t.Run("a member can steer and stop only their own Session", func(t *testing.T) {
		member := func(name string) identity.Caller {
			a := must(iam.NewAccount(iam.NewAccountProps{Email: name + "@example.com", DisplayName: name}, nil))
			require.NoError(t, iampg.NewAccountRepository(db).Write(ctx, a))
			u := must(iam.NewUser(iam.NewUserProps{PrincipalProps: principal(name), AccountID: a.ID()}, nil))
			require.NoError(t, iampg.NewUserRepository(db).Write(ctx, u))
			grant(u.ID(), iam.RoleMember)
			return identity.Caller{OrganizationID: org.ID(), Actor: identity.Actor{Kind: identity.ActorUser, PrincipalID: u.ID()}}
		}
		delegator, other := member("chris"), member("sam")
		_, err := svc.ArchiveProfile(ctx, delegator, p.ID, true)
		require.ErrorIs(t, err, authorization.ErrDenied)
		next := must(svc.Start(ctx, delegator, item.ID(), o.StartSessionInput{AgentID: agent.ID()}))
		_, err = svc.Steer(ctx, other, next.ID, "stop")
		require.ErrorIs(t, err, authorization.ErrDenied)
		_, err = svc.Cancel(ctx, other, next.ID)
		require.ErrorIs(t, err, authorization.ErrDenied)
		_, err = svc.Steer(ctx, delegator, next.ID, "test")
		require.NoError(t, err)
		_, err = svc.Cancel(ctx, delegator, next.ID)
		require.NoError(t, err)
	})
}

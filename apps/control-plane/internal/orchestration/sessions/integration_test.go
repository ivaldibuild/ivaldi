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
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/comments"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/migrations"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/sessions"
	outboxm "github.com/ivaldibuild/ivaldi-control-plane/internal/outbox/migrations"
	outboxpg "github.com/ivaldibuild/ivaldi-control-plane/internal/outbox/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/provenance/changes"
	provenancem "github.com/ivaldibuild/ivaldi-control-plane/internal/provenance/migrations"
	provenancepg "github.com/ivaldibuild/ivaldi-control-plane/internal/provenance/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/fleet"
	channel "github.com/ivaldibuild/ivaldi-control-plane/internal/runner/inbox"
	runnerm "github.com/ivaldibuild/ivaldi-control-plane/internal/runner/migrations"
	runnerpg "github.com/ivaldibuild/ivaldi-control-plane/internal/runner/postgres"
	vc "github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	vcm "github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol/migrations"
	vcpg "github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	itemservice "github.com/ivaldibuild/ivaldi-control-plane/internal/workitem/items"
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
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

type verifier struct{ user, org, worker string }

type failingSources struct{ err error }

func (s failingSources) GetSource(context.Context, string, string) (*vc.Source, error) {
	return nil, s.err
}

type gitMinter struct {
	t     *testing.T
	calls int
	err   error
}

func (g *gitMinter) ScopedInstallationToken(_ context.Context, at vcs.Endpoint, ids []string) (string, time.Time, error) {
	g.calls++
	require.Equal(g.t, "42", at.InstallationID)
	require.Equal(g.t, []string{"99"}, ids)
	if g.err != nil {
		return "", time.Time{}, g.err
	}
	return "git-secret", time.Now().Add(time.Hour), nil
}

func (v verifier) Verify(_ context.Context, bearer string) (*identity.Claims, error) {
	if bearer == "worker" {
		return &identity.Claims{Subject: v.worker, Kind: identity.ActorWorkload, OrganizationID: v.org}, nil
	}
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
	db := databasetest.New(t, iamm.FS, migrations.FS, itemm.FS, runnerm.FS, vcm.FS, provenancem.FS, auditm.FS, outboxm.FS)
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
	require.NoError(t, o.RegisterAgentSetting(defs, iampg.NewAgentRepository(db)))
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
	minter := &gitMinter{t: t}
	provider := &fakeProvider{number: 7}
	workItems := must(itemservice.NewService(
		itemservice.WithWorkItemRepo(items), itemservice.WithProjects(projectLookup{project}), itemservice.WithTeams(activeTeams{}),
		itemservice.WithPrincipals(iampg.NewPrincipalRepository(db)), itemservice.WithAccessRepo(access), itemservice.WithAuthorizer(authz),
		itemservice.WithTransactor(writer.Tx), itemservice.WithOutboxRecorder(writer.Outbox), itemservice.WithAuditRecorder(writer.Audit)))
	merges := must(changes.NewMergeRecorder(provenancepg.NewChangeRepository(db), writer))
	recordedChanges := must(changes.NewChangeService(
		changes.WithChangeRepo(provenancepg.NewChangeRepository(db)), changes.WithAuthorizer(authz),
		changes.WithTransactor(writer.Tx), changes.WithOutboxRecorder(writer.Outbox), changes.WithAuditRecorder(writer.Audit)))
	workerFleet := must(fleet.NewReader(workers, iampg.NewPrincipalReader(db), inbox, time.Minute))
	deps := sessions.Dependencies{Agents: iampg.NewAgentRepository(db), Fleet: workerFleet, Connections: vcpg.NewConnectionRepository(db), GitTokens: minter, PullRequests: provider, WorkItems: workItems, Changes: recordedChanges, Merges: merges, Store: store, Items: items, Projects: projectLookup{project}, Sources: vcpg.NewSourceRepository(db),
		Settings: must(workspace.NewSettingResolver(settings, defs, settings)), Configs: configs, Access: access, Identities: must(identities.NewService(repo, issuer, "https://example.com", nil, writer)),
		Pools: pools, Workers: workers, Principals: iampg.NewPrincipalReader(db), Inbox: inbox, HeartbeatInterval: time.Minute, Authorizer: authz, Writer: writer}
	commentRepo, github := postgres.NewCommentRepository(db), &fakeComments{}
	replies := must(comments.NewReplies(commentRepo, deps.Sources, deps.Connections, github, "https://example.com", "ivaldi-app"))
	deps.Watcher = replies
	svc := must(sessions.NewService(deps))
	port := 0
	server := must(api.New(&config.Config{Port: &port, ExternalURL: "https://example.com"}, "test", logging.NewMockLogger(), api.WithRoutes(sessions.NewController(svc)), api.WithVerifier(verifier{user.ID(), org.ID(), worker.ID()})))
	requestAs := func(bearer, method, path, body string, code int) json.RawMessage {
		t.Helper()
		req := httptest.NewRequest(method, api.BasePath+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+bearer)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		require.Equal(t, code, rec.Code, "%s %s: %s", method, path, rec.Body.String())
		if strings.HasSuffix(path, "/credentials") && code == 200 {
			require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		}
		var out struct {
			Data json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.Data
	}
	call := func(method, path, body string, code int) json.RawMessage {
		t.Helper()
		return requestAs("user", method, path, body, code)
	}
	profiles := "/projects/" + project.ID() + "/sandbox-profiles"
	var p o.SandboxProfile
	require.NoError(t, json.Unmarshal(call("POST", profiles, `{"name":"Go","base":"snapshot","egress":["example.com"]}`, 201), &p))
	require.Equal(t, "4h0m0s", p.MaxDuration)
	path := "/sandbox-profiles/" + p.ID
	setup := func() (out sessions.Setup) {
		t.Helper()
		require.NoError(t, json.Unmarshal(call("GET", "/projects/"+project.ID()+"/session-setup", "", 200), &out))
		return out
	}
	require.Nil(t, setup().SandboxProfile)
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
	input := `{"agent_id":"` + agent.ID() + `","instructions":"Fix","mode":"direct"}`
	call("POST", start, input, 422)
	require.False(t, setup().Agents[0].HasAccess)
	grant(agent.ID(), iam.RoleViewer)
	ready := setup()
	require.Equal(t, p.ID, ready.SandboxProfile.ID)
	require.Equal(t, pool.ID(), *ready.WorkerPoolID)
	require.Len(t, ready.WorkerPools, 1)
	require.Zero(t, ready.WorkerPools[0].OnlineWorkers)
	builder := sessions.SetupAgent{
		RunConfig:   o.RunConfig{Harness: "opencode", Model: "example", ModelCredential: "model-key", Tools: []string{"read"}, MaxTurns: 5, MaxCost: 1.2},
		ID:          agent.ID(),
		DisplayName: "Builder",
		HasAccess:   true,
	}
	require.Equal(t, []sessions.SetupAgent{builder}, ready.Agents)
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
	var running runner.PoolSummary
	require.NoError(t, json.Unmarshal(call("GET", session+"/worker-pool", "", 200), &running))
	require.Equal(t, "Pool", running.DisplayName)
	require.Equal(t, 1, running.OnlineWorkers)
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

	t.Run("the default Agent says why it can't work in the Project", func(t *testing.T) {
		agents := iampg.NewAgentRepository(db)
		look := func() sessions.DefaultAgent {
			t.Helper()
			found := *must(svc.DefaultAgent(ctx, org.ID(), project.ID()))
			require.Equal(t, found, setup().DefaultAgent)
			return found
		}
		require.Equal(t, sessions.DefaultAgent{Problem: sessions.DefaultAgentNotSet}, look())

		chosen := must(iam.NewAgent(iam.NewAgentProps{PrincipalProps: principal("Chosen"), Slug: "chosen"}, nil))
		require.NoError(t, agents.Write(ctx, chosen))
		set(o.SettingDefaultAgent, chosen.ID())
		want := sessions.DefaultAgent{AgentID: chosen.ID(), DisplayName: "Chosen", Level: workspace.LevelProject, Problem: sessions.DefaultAgentNoAccess}
		require.Equal(t, want, look())

		grant(chosen.ID(), iam.RoleMember)
		want.Problem = sessions.DefaultAgentNoModel
		require.Equal(t, want, look())

		require.NoError(t, configs.Upsert(ctx, must(o.NewAgentConfig(o.NewAgentConfigProps{OrganizationID: org.ID(), AgentID: chosen.ID(), RunConfig: o.RunConfig{Model: "example", ModelCredential: "model-key"}}))))
		want.Problem = ""
		require.Equal(t, want, look())

		require.NoError(t, chosen.Suspend())
		require.NoError(t, agents.Write(ctx, chosen))
		want.Problem = sessions.DefaultAgentInactive
		require.Equal(t, want, look())
		def := must(defs.ForScope(scope, o.SettingDefaultAgent))
		for _, value := range []string{chosen.ID(), id.New("prn"), "Chosen"} {
			require.ErrorIs(t, def.ValidateValue(ctx, scope, must(json.Marshal(value))), workspace.ErrInvalid)
		}
	})

	t.Run("only someone who manages Worker Pools can choose another", func(t *testing.T) {
		second := must(runner.NewWorkerPool(runner.CreateWorkerPoolInput{OrganizationID: org.ID(), DisplayName: "Second", SandboxProvider: "boat"}))
		require.NoError(t, pools.CreateWorkerPool(ctx, second))
		peer := must(iam.NewWorkload(iam.NewWorkloadProps{PrincipalProps: principal("Second worker"), Component: iam.ComponentWorker, Pool: second.ID()}, nil))
		require.NoError(t, workers.Write(ctx, peer))
		require.NoError(t, inbox.RecordHeartbeat(ctx, runner.Recipient{OrganizationID: org.ID(), PrincipalID: peer.ID()}, heartbeat))
		onSecond := `{"agent_id":"` + agent.ID() + `","worker_pool_id":"` + second.ID() + `"}`
		call("POST", start, onSecond, 403)
		require.Len(t, setup().WorkerPools, 1)

		require.NoError(t, resources.RegisterResource(ctx, iam.Resource{ID: org.ID(), OrganizationID: org.ID(), Type: iam.ResourceOrganization}))
		roleID, _ := iam.BuiltInRoleID(iam.RoleAdmin)
		userID := user.ID()
		onOrganization := must(iam.NewGrant(iam.NewGrantProps{OrganizationID: org.ID(), PrincipalID: &userID, ResourceID: org.ID(), RoleID: roleID, GrantedByPrincipalID: userID}, nil))
		require.NoError(t, iampg.NewGrantRepository(db).Write(ctx, onOrganization))
		require.Len(t, setup().WorkerPools, 2)
		var elsewhere o.Session
		require.NoError(t, json.Unmarshal(call("POST", start, onSecond, 201), &elsewhere))
		require.Equal(t, second.ID(), elsewhere.WorkerPoolID)
		call("POST", "/sessions/"+elsewhere.ID+"/stop", "", 200)
	})

	member := func(t *testing.T, name string) identity.Caller {
		a := must(iam.NewAccount(iam.NewAccountProps{Email: name + "@example.com", DisplayName: name}, nil))
		require.NoError(t, iampg.NewAccountRepository(db).Write(ctx, a))
		u := must(iam.NewUser(iam.NewUserProps{PrincipalProps: principal(name), AccountID: a.ID()}, nil))
		require.NoError(t, iampg.NewUserRepository(db).Write(ctx, u))
		grant(u.ID(), iam.RoleMember)
		return identity.Caller{OrganizationID: org.ID(), Actor: identity.Actor{Kind: identity.ActorUser, PrincipalID: u.ID()}}
	}
	t.Run("a member can steer and stop only their own Session", func(t *testing.T) {
		delegator, other := member(t, "chris"), member(t, "sam")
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

	heartbeat.Contracts["steer"] = []int32{1}
	heartbeat.Contracts["stop"] = []int32{1}
	holder := identity.Caller{OrganizationID: org.ID(), Actor: identity.Actor{Kind: identity.ActorWorkload, PrincipalID: worker.ID()}}
	caller := identity.Caller{OrganizationID: org.ID(), Actor: identity.Actor{Kind: identity.ActorUser, PrincipalID: user.ID()}}
	runnerAPI := channel.NewService(inbox, workers, runnerpg.NewWorkerPoolKeyRepository(db), time.Minute)
	runnerAPI.SetLeaseRenewer(svc.RenewLeases)
	beat := func() {
		_, err := runnerAPI.Heartbeat(ctx, holder, heartbeat)
		require.NoError(t, err)
	}
	beat()
	post := func(path, body string, code int) json.RawMessage {
		t.Helper()
		return requestAs("worker", "POST", "/worker/sessions/"+path, body, code)
	}
	claim := func() *w.ClaimedSession {
		var c w.ClaimResult
		require.NoError(t, json.Unmarshal(post("claim", "", 200), &c))
		return c.Session
	}
	startRun := func(sources ...string) *o.Session {
		return must(svc.Start(ctx, caller, item.ID(), o.StartSessionInput{AgentID: agent.ID(), Sources: sources}))
	}
	readRun := func(id string) *o.Session { return must(store.Session(ctx, org.ID(), id, false)) }
	call("POST", "/worker/sessions/claim", "", 403)
	require.Nil(t, claim())

	// Set up an actual Source so credential scope comes from the Session.
	conn := must(vc.NewConnection(vc.NewConnectionProps{OrganizationID: org.ID(), Provider: vcs.ProviderGitHub, HostURL: "https://github.com", AuthKind: vc.AuthKindAppInstallation, ExternalAccountID: "42", LookupFrom: vcs.LookupFromControlPlane, Status: vc.StatusActive}, nil))
	require.NoError(t, vcpg.NewConnectionRepository(db).CreateConnection(ctx, conn))
	src := must(vc.NewSource(vc.NewSourceProps{OrganizationID: org.ID(), ConnectionID: conn.ID(), Provider: conn.Provider(), HostURL: conn.HostURL(), WorkspaceID: project.WorkspaceID(), ProjectID: project.ID(),
		Repository: vcs.Repository{ExternalID: "99", FullName: "acme/api", DefaultBranch: "main", Visibility: "private", CloneURL: "https://github.com/acme/api.git"}}, nil))
	require.NoError(t, vcpg.NewSourceRepository(db).CreateSource(ctx, src))
	first := startRun(src.ID())
	second := startRun()
	// A separate transaction holding the oldest row must not stall another claim.
	require.NoError(t, writer.Tx.WithinTx(ctx, func(tx context.Context) error {
		locked, err := store.NextQueued(tx, org.ID(), pool.ID(), runner.WorkerReport{TakesPlans: true})
		require.NoError(t, err)
		require.Equal(t, first.ID, locked.ID)
		limited, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		other := must(svc.Claim(limited, holder))
		require.Equal(t, second.ID, other.Session.ID)
		return nil
	}))
	must(svc.Steer(ctx, caller, first.ID, "before"))
	spec := claim()
	require.Equal(t, first.ID, spec.ID)
	require.Equal(t, "Fix the build", spec.Title)
	require.Equal(t, "example", spec.Model)
	require.Equal(t, "acme/api", spec.Sources[0].Path)
	require.Equal(t, agent.ID(), spec.AgentID)
	require.Equal(t, "Builder", spec.AgentName)
	require.NotContains(t, string(must(json.Marshal(spec))), "git-secret")
	require.Nil(t, claim())
	require.Equal(t, o.Provisioning, readRun(first.ID).Status)

	// A peer in the same pool has no authority over the lease.
	other := must(iam.NewWorkload(iam.NewWorkloadProps{PrincipalProps: principal("Peer"), Component: iam.ComponentWorker, Pool: pool.ID()}, nil))
	require.NoError(t, workers.Write(ctx, other))
	peer := holder
	peer.Actor.PrincipalID = other.ID()
	_, err = svc.Credentials(ctx, peer, first.ID)
	require.ErrorIs(t, err, authorization.ErrDenied)
	_, err = svc.Finish(ctx, peer, first.ID, w.FinishSession{Status: "failed", Reason: "harness_failed"})
	require.ErrorIs(t, err, authorization.ErrDenied)
	// A Connection may have been rerouted since the worker claimed the Session.
	require.NoError(t, db.Exec("UPDATE version_control.connections SET lookup_from='data_plane', lookup_pool='private' WHERE id=?", conn.ID()).Error)
	post(first.ID+"/credentials", "", 409)
	require.Zero(t, minter.calls)
	require.NoError(t, db.Exec("UPDATE version_control.connections SET lookup_from='control_plane', lookup_pool=NULL WHERE id=?", conn.ID()).Error)
	// The worker reads the type, so that it fails the Session at once and says why.
	minter.err = &vcs.PermissionError{Missing: []string{"Contents: Read and write"}}
	ask := httptest.NewRequest(http.MethodPost, api.BasePath+"/worker/sessions/"+first.ID+"/credentials", nil)
	ask.Header.Set("Authorization", "Bearer worker")
	refused := httptest.NewRecorder()
	server.Handler().ServeHTTP(refused, ask)
	require.Equal(t, http.StatusConflict, refused.Code)
	require.Contains(t, refused.Header().Get("Content-Type"), "application/problem+json")
	require.Contains(t, refused.Body.String(), w.ProblemRepositoryPermission)
	require.Contains(t, refused.Body.String(), "Contents: Read and write")
	minter.err = nil
	for range 2 {
		var issued w.SessionCredentials
		require.NoError(t, json.Unmarshal(post(first.ID+"/credentials", "", 200), &issued))
		require.NotEmpty(t, issued.Token)
		require.Equal(t, "git-secret", issued.Git[0].Token)
		require.Equal(t, []string{src.ID()}, issued.Git[0].Sources)
	}
	var audits []string
	require.NoError(t, db.Table("audit.records").Where("resource_id=? AND type='session.git_token_issued'", first.ID).Pluck("after::text", &audits).Error)
	require.Len(t, audits, 2)
	require.NotContains(t, strings.Join(audits, ""), "git-secret")
	unreported := readRun(second.ID)
	heartbeat.ActiveSessionIDs = &[]string{first.ID}
	beat()
	require.Equal(t, unreported.LeaseExpiresAt, readRun(second.ID).LeaseExpiresAt)
	renewed := readRun(first.ID)
	require.True(t, renewed.LeaseExpiresAt.After(spec.LeaseExpiresAt))

	// Retry an overlapping batch after an interleaved human event.
	batch := w.EventBatch{Events: []w.WorkerEvent{
		{Kind: "status_changed", Body: json.RawMessage(`{"status":"running"}`), OccurredAt: time.Now(), Sequence: 1},
		{Kind: "message", Body: json.RawMessage(`{"text":"hello"}`), OccurredAt: time.Now(), Sequence: 3},
	}}
	uploadTo := func(session string, code int) { post(session+"/events", string(must(json.Marshal(batch))), code) }
	upload := func(code int) { uploadTo(first.ID, code) }
	upload(422)
	require.Equal(t, o.Provisioning, readRun(first.ID).Status)
	batch.Events[1].Sequence = 2
	upload(200)
	require.True(t, readRun(first.ID).LeaseExpiresAt.After(*renewed.LeaseExpiresAt))
	must(svc.Steer(ctx, caller, first.ID, "during"))
	upload(200)
	// Only a question makes a Session wait.
	batch.Events = append(batch.Events, w.WorkerEvent{Kind: "status_changed", Body: json.RawMessage(`{"status":"waiting"}`), OccurredAt: time.Now(), Sequence: 3})
	upload(422)
	batch.Events = []w.WorkerEvent{
		{Kind: "status_changed", Body: json.RawMessage(`{"status":"running"}`), OccurredAt: time.Now(), Sequence: 3},
		{Kind: "setup", Body: json.RawMessage(`{"command":"make"}`), OccurredAt: time.Now(), Sequence: 4},
	}
	upload(200)
	for range 2 {
		post(first.ID+"/finish", `{"status":"succeeded","summary":"done"}`, 200)
	}
	post(first.ID+"/credentials", "", 409)
	require.True(t, must(repo.Get(ctx, org.ID(), first.PrincipalID)).Revoked())
	require.Equal(t, "done", readRun(first.ID).Summary)
	events := must(store.Events(ctx, org.ID(), first.ID, 0, 100))
	require.Len(t, events, 8)
	require.Equal(t, "message", events[4].Kind)
	require.Contains(t, string(post("status", `{"session_ids":["`+first.ID+`"]}`, 200)), "succeeded")
	must(svc.Cancel(ctx, caller, second.ID))
	// Its worker learns from a refusal that it was cancelled, and may then only
	// add what the harness did last.
	batch = w.EventBatch{Events: []w.WorkerEvent{
		{Kind: "status_changed", Body: json.RawMessage(`{"status":"running"}`), OccurredAt: time.Now(), Sequence: 1},
		{Kind: "usage", Body: json.RawMessage(`{"cost_usd":0.5}`), OccurredAt: time.Now(), Sequence: 2},
	}}
	uploadTo(second.ID, 409)
	batch.Stopped = true
	uploadTo(second.ID, 200)
	uploadTo(second.ID, 200)
	uploadTo(first.ID, 409)
	require.Equal(t, o.Cancelled, readRun(second.ID).Status)
	require.Nil(t, readRun(second.ID).LeaseExpiresAt)
	events = must(store.Events(ctx, org.ID(), second.ID, 0, 100))
	require.Equal(t, "usage", events[len(events)-1].Kind)
	require.Equal(t, "status_changed", events[len(events)-2].Kind)
	require.Contains(t, string(events[len(events)-2].Body), "cancelled")
	var commands []string
	for _, message := range must(inbox.Read(ctx, recipient, 0)) {
		if message.Type == o.WorkAvailable {
			continue
		}
		var control w.Control
		require.NoError(t, json.Unmarshal(message.Body, &control))
		commands = append(commands, message.Type+" "+control.SessionID+" "+control.Message)
	}
	require.Equal(t, []string{"steer " + first.ID + " before", "steer " + first.ID + " during", "stop " + second.ID + " "}, commands)

	t.Run("Claude needs a compatible worker at dispatch and claim", func(t *testing.T) {
		saved := cfg.Snapshot().RunConfig
		setRun := func(run o.RunConfig) {
			_, err := cfg.Update("Build", run)
			require.NoError(t, err)
			require.NoError(t, configs.Upsert(ctx, cfg))
		}
		setRun(o.RunConfig{Harness: "claude-code", Model: "bedrock/anthropic.claude-test", ModelCredential: "team"})
		_, err := svc.Start(ctx, caller, item.ID(), o.StartSessionInput{AgentID: agent.ID()})
		require.ErrorIs(t, err, o.ErrNoWorker)
		route := w.ModelRoute{Harness: "claude-code", Provider: "bedrock", Credential: "team"}
		heartbeat.ModelRoutes = &[]w.ModelRoute{route}
		beat()
		queued := startRun()
		heartbeat.ModelRoutes = nil
		beat()
		require.Nil(t, claim(), "a downgraded worker cannot claim it")
		setRun(saved)
		compatible := startRun()
		require.Equal(t, compatible.ID, claim().ID, "skip incompatible head of queue")
		_, err = svc.Cancel(ctx, caller, compatible.ID)
		require.NoError(t, err)
		route.Provider = "anthropic"
		heartbeat.ModelRoutes = &[]w.ModelRoute{route}
		beat()
		require.Nil(t, claim(), "same credential name but wrong provider")
		route.Provider = "bedrock"
		heartbeat.ModelRoutes = &[]w.ModelRoute{route}
		beat()
		require.Equal(t, queued.ID, claim().ID)
		_, err = svc.Cancel(ctx, caller, queued.ID)
		require.NoError(t, err)
		heartbeat.ModelRoutes = nil
		beat()
	})

	t.Run("a subscription belongs to the person who started the Session", func(t *testing.T) {
		owner := member(t, "subscription")
		saved := cfg.Snapshot().RunConfig
		configure := func(run o.RunConfig) {
			_, err := cfg.Update("Build", run)
			require.NoError(t, err)
			require.NoError(t, configs.Upsert(ctx, cfg))
		}
		personal := o.RunConfig{Harness: "claude-code", Model: "anthropic/claude-sonnet-4-6", ModelCredential: "personal", ClaudeSubscription: true}
		configure(personal)
		advertise := func(id string) {
			heartbeat.ModelRoutes = &[]w.ModelRoute{{Harness: personal.Harness, Provider: "anthropic", Credential: personal.ModelCredential, OwnerPrincipalID: id}}
			beat()
		}
		advertise(owner.Actor.PrincipalID)
		request := o.StartSessionInput{AgentID: agent.ID()}
		_, err := svc.Start(ctx, owner, item.ID(), request)
		require.Error(t, err, "must confirm subscription use")
		request.ClaudeSubscription = true
		_, err = svc.Start(ctx, caller, item.ID(), request)
		require.ErrorIs(t, err, o.ErrNoWorker, "even a manager cannot use someone else's subscription")
		run := must(svc.Start(ctx, owner, item.ID(), request))
		require.True(t, readRun(run.ID).ClaudeSubscription)
		configure(saved) // Existing Sessions keep their original payment method.
		advertise("")
		require.Nil(t, claim(), "do not switch to an API key with the same name")
		advertise(caller.Actor.PrincipalID)
		require.Nil(t, claim(), "the owner's credential has moved")
		advertise(owner.Actor.PrincipalID)
		spec := claim()
		require.NotNil(t, spec)
		require.True(t, spec.ClaudeSubscription)
		require.Equal(t, owner.Actor.PrincipalID, spec.DelegatorPrincipalID)
		_, err = svc.Steer(ctx, caller, run.ID, "continue")
		require.ErrorIs(t, err, authorization.ErrDenied)
		_, err = svc.ApprovePlan(ctx, caller, run.ID, "plan")
		require.ErrorIs(t, err, authorization.ErrDenied)
		_, err = svc.Steer(ctx, owner, run.ID, "continue")
		require.NoError(t, err)
		_, err = svc.Cancel(ctx, caller, run.ID)
		require.NoError(t, err, "managers can still cancel")
		heartbeat.ModelRoutes = nil
		beat()
	})

	t.Run("a Session calls Ivaldi's own tools", func(t *testing.T) {
		require.NoError(t, resources.RegisterResource(ctx, iam.Resource{ID: src.ID(), OrganizationID: org.ID(), Type: iam.ResourceSource, ParentID: project.ID()}))
		grant(agent.ID(), iam.RoleMember)
		beat()
		var fixture toolFixture
		fixture = toolFixture{
			service:  svc,
			provider: provider,
			db:       db,
			person:   caller,
			worker:   holder,
			items:    items,
			itemID:   item.ID(),
			agentID:  agent.ID(),
			claim:    claim,
			changes:  recordedChanges,
			start: func(tools ...string) *o.Session {
				_, err := cfg.Update("Build", o.RunConfig{Harness: "opencode", Tools: tools})
				require.NoError(t, err)
				require.NoError(t, configs.Upsert(ctx, cfg))
				run := startRun(src.ID())
				fixture.claimed = claim()
				require.Equal(t, run.ID, fixture.claimed.ID)
				return run
			},
		}
		lastMessage := func() w.Message {
			messages := must(inbox.Read(ctx, recipient, 0))
			last := messages[len(messages)-1]
			return w.Message{Type: last.Type, ContractVersion: last.ContractVersion, Body: last.Body}
		}
		testTools(t, fixture)
		testQuestions(t, fixture, func() {
			heartbeat.Contracts[runner.Answer] = []int32{1}
			beat()
		}, lastMessage)
		testPlans(t, fixture, func() {
			heartbeat.Contracts[runner.Answer] = []int32{1, 2}
			beat()
		}, lastMessage)
		testPullRequestOutcomes(t, &fixture, src.ID(), lastMessage)
		accounts := people{}
		testComments(t, commentFixture{
			toolFixture: &fixture,
			comments: must(comments.NewService(comments.Dependencies{
				Tx: writer.Tx, Comments: commentRepo, Store: store, Items: items, People: accounts, Sessions: svc, Replies: replies,
			})),
			replies:   replies,
			github:    github,
			people:    accounts,
			source:    src,
			colleague: member(t, "kim"),
			upgrade: func() {
				heartbeat.Contracts[runner.WorkAvailable] = []int32{1, 2}
				beat()
			},
			lastMessage: lastMessage,
			defaultID:   must(svc.DefaultAgent(ctx, org.ID(), project.ID())).AgentID,
			suspend: func(agentID string, suspended bool) {
				a := must(iampg.NewAgentRepository(db).Get(ctx, org.ID(), agentID))
				if suspended {
					require.NoError(t, a.Suspend())
				} else {
					require.NoError(t, a.Reactivate())
				}
				require.NoError(t, iampg.NewAgentRepository(db).Write(ctx, a))
			},
		})
	})

	// A transient read failure must leave the head queued and the identity live.
	invalid := startRun(src.ID())
	retry := deps
	retry.Sources = failingSources{context.DeadlineExceeded}
	_, err = must(sessions.NewService(retry)).Claim(ctx, holder)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, o.Queued, readRun(invalid.ID).Status)
	require.False(t, must(repo.Get(ctx, org.ID(), invalid.PrincipalID)).Revoked())

	// A permanently invalid head must be retired before claiming the next row.
	src.Archive()
	require.NoError(t, vcpg.NewSourceRepository(db).UpdateSource(ctx, src))
	lost := startRun()
	require.Equal(t, lost.ID, claim().ID)
	rejected := readRun(invalid.ID)
	require.Equal(t, o.Failed, rejected.Status)
	require.Equal(t, o.InvalidSpec, rejected.StatusReason)
	require.Nil(t, rejected.LeaseExpiresAt)
	require.Empty(t, rejected.WorkerPrincipalID)
	require.True(t, must(repo.Get(ctx, org.ID(), invalid.PrincipalID)).Revoked())
	require.Len(t, must(store.Events(ctx, org.ID(), invalid.ID, 0, 100)), 2)
	heartbeat.ActiveSessionIDs = &[]string{lost.ID}
	require.NoError(t, db.Exec("UPDATE orchestration.sessions SET lease_expires_at=now()-interval '1 second' WHERE id=?", lost.ID).Error)
	beat()
	post(lost.ID+"/credentials", "", 409)
	post(lost.ID+"/finish", `{"status":"failed","reason":"harness_failed"}`, 409)
	require.NoError(t, svc.ExpireLeases(ctx))
	require.NoError(t, svc.ExpireLeases(ctx))
	failed := readRun(lost.ID)
	require.Equal(t, o.Failed, failed.Status)
	require.Equal(t, "runner_lost", failed.StatusReason)
	require.Nil(t, failed.LeaseExpiresAt)
	require.True(t, must(repo.Get(ctx, org.ID(), lost.PrincipalID)).Revoked())
}

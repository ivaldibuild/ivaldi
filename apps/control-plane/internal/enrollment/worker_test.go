package enrollment

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	iammigrations "github.com/ivaldibuild/ivaldi-control-plane/internal/iam/migrations"
	iampg "github.com/ivaldibuild/ivaldi-control-plane/internal/iam/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/workloadauth"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/fleet"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/migrations"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/pools"
	runnerpg "github.com/ivaldibuild/ivaldi-control-plane/internal/runner/postgres"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func TestWorkerEnrolment(t *testing.T) {
	w := newWorld(t)
	pool := must(runner.NewWorkerPool(runner.CreateWorkerPoolInput{OrganizationID: org, DisplayName: "West", SandboxProvider: "boat"}))
	w.pools[pool.ID()] = pool
	issue := func() string {
		t.Helper()
		out, err := w.svc.CreateWorker(ctx, ada, org, pool.ID())
		require.NoError(t, err)
		return out.Token
	}
	token := issue()
	_, err := w.svc.Redeem(ctx, RedeemInput{Token: token, Method: MethodBearer})
	require.ErrorIs(t, err, delivery.ErrInvalid)
	clusterToken := mustCreate(t, w, MethodBearer)
	_, err = w.svc.RedeemWorker(ctx, clusterToken.Token)
	require.ErrorIs(t, err, delivery.ErrInvalid)
	agent := must(w.svc.Redeem(ctx, RedeemInput{Token: clusterToken.Token, Method: MethodBearer}))
	_, err = w.svc.RenewWorker(ctx, bearerCaller(agent))
	require.ErrorIs(t, err, errNotWorker)

	worker := must(w.svc.RedeemWorker(ctx, token))
	require.Equal(t, pool.ID(), worker.WorkerPoolID)
	_, err = w.svc.RedeemWorker(ctx, token)
	require.ErrorIs(t, err, iam.ErrAlreadyUsed)
	second := must(w.svc.RedeemWorker(ctx, issue()))
	assert.NotEqual(t, worker.WorkloadPrincipalID, second.WorkloadPrincipalID)
	for _, result := range []*WorkerRedeemed{worker, second} {
		workload := w.workloads[result.WorkloadPrincipalID]
		assert.True(t, workload.Active())
		assert.Equal(t, iam.ComponentWorker, workload.Component())
		assert.Equal(t, pool.ID(), workload.Pool())
		assert.Equal(t, iam.CredentialBearerToken, result.CredentialKind)
	}
	caller := identity.Caller{Actor: identity.Actor{PrincipalID: worker.WorkloadPrincipalID, Kind: identity.ActorWorkload}, OrganizationID: org, CredentialID: worker.CredentialID}
	_, err = w.svc.Renew(ctx, caller)
	require.ErrorIs(t, err, delivery.ErrNotRuntimeAgent)
	renewed := must(w.svc.RenewWorker(ctx, caller))
	assert.NotEqual(t, *worker.WorkloadToken, *renewed.WorkloadToken)
	assert.Equal(t, t0.Add(DefaultGracePeriod), *w.credentials[worker.CredentialID].NotAfter())
	_, err = w.svc.RenewWorker(ctx, caller)
	require.ErrorIs(t, err, iam.ErrStatus)

	// The worker decodes both responses with its own types.
	var enrolled workerapi.EnrolledWorker
	require.NoError(t, json.Unmarshal(must(json.Marshal(worker)), &enrolled))
	assert.Equal(t, workerapi.EnrolledWorker{
		WorkerPoolID: pool.ID(), OrganizationID: org, WorkloadPrincipalID: worker.WorkloadPrincipalID,
		WorkerCredential: workerapi.WorkerCredential{
			CredentialID: worker.CredentialID, WorkloadToken: *worker.WorkloadToken, ExpiresAt: worker.ExpiresAt,
		},
	}, enrolled)
	var credential workerapi.WorkerCredential
	require.NoError(t, json.Unmarshal(must(json.Marshal(renewed)), &credential))
	assert.Equal(t, workerapi.WorkerCredential{
		CredentialID: renewed.CredentialID, WorkloadToken: *renewed.WorkloadToken, ExpiresAt: renewed.ExpiresAt,
	}, credential)

	records := string(must(json.Marshal(w.audit))) + string(must(json.Marshal(w.envelopes)))
	for _, secret := range []string{token, *worker.WorkloadToken, *renewed.WorkloadToken} {
		assert.NotContains(t, records, secret)
	}

	unused := issue()
	pool.Archive()
	_, err = w.svc.CreateWorker(ctx, ada, org, pool.ID())
	require.ErrorIs(t, err, runner.ErrArchived)
	_, err = w.svc.RedeemWorker(ctx, unused)
	require.ErrorIs(t, err, runner.ErrArchived)
	caller.CredentialID = renewed.CredentialID
	_, err = w.svc.RenewWorker(ctx, caller)
	require.ErrorIs(t, err, runner.ErrArchived)
	pool.Restore()
	clock.Fix(t, t0.Add(DefaultEnrollmentTokenTTL+time.Second))
	_, err = w.svc.RedeemWorker(ctx, unused)
	require.ErrorIs(t, err, iam.ErrExpired)
}

type denyWorkerManagement struct{ request authorization.Request }

func (d *denyWorkerManagement) Authorize(_ context.Context, r authorization.Request) (authorization.Decision, error) {
	d.request = r
	return authorization.Decision{Outcome: authorization.OutcomeDeny}, nil
}

func TestWorkerEnrolmentRequiresPoolManagementOnOrganization(t *testing.T) {
	authz := &denyWorkerManagement{}
	w := newWorld(t, WithAuthorizer(authz))
	_, err := w.svc.CreateWorker(ctx, ada, org, id.New("wpl"))
	require.ErrorIs(t, err, authorization.ErrDenied)
	assert.Equal(t, org, authz.request.ResourceID)
	assert.Equal(t, runner.PermissionWorkerPoolManage, authz.request.Permission)
	assert.Empty(t, w.tokens)
}

// Run both controllers against PostgreSQL and authenticate the actual
// bearer credentials through the same verifier the API uses.
func TestWorkerPoolOverHTTP(t *testing.T) {
	db := databasetest.New(t, iammigrations.FS, migrations.FS)
	organization := must(iam.NewOrganization(iam.NewOrganizationProps{DisplayName: "Acme"}, ptr(org)))
	require.NoError(t, iampg.NewOrganizationRepository(db).Write(ctx, organization))
	account := must(iam.NewAccount(iam.NewAccountProps{Email: "ada@example.com", DisplayName: "Ada"}, nil))
	require.NoError(t, iampg.NewAccountRepository(db).Write(ctx, account))
	user := must(iam.NewUser(iam.NewUserProps{PrincipalProps: iam.PrincipalProps{OrganizationID: org, DisplayName: "Ada"}, AccountID: account.ID()}, &ada.PrincipalID))
	require.NoError(t, iampg.NewUserRepository(db).Write(ctx, user))

	repo := runnerpg.NewWorkerPoolRepository(db)
	workloads := iampg.NewWorkloadRepository(db)
	credentials := iampg.NewWorkloadCredentialRepository(db)
	principals := iampg.NewPrincipalRepository(db)
	store := newStore(t)
	writer := change.Writer{Tx: database.NewTransactor(db), Audit: auditLog{store}, Outbox: outboxLog{store}}
	revoker := must(NewRevoker(principals, workloads, credentials, writer))
	inboxes := runnerpg.NewInboxStore(db)
	workers := must(fleet.NewReader(workloads, iampg.NewPrincipalReader(db), inboxes, time.Minute))
	service := must(pools.NewService(repo, workers, revoker, allow{}, writer))
	enrolments := must(NewService(WithWorkloadRepo(workloads), WithCredentialRepo(credentials), WithPrincipalRepo(principals),
		WithEnrollmentTokenRepo(iampg.NewWorkloadEnrollmentTokenRepository(db)), WithClusters(fakeClusters{store}), WithWorkerPools(repo),
		WithTransactor(writer.Tx), WithAuditRecorder(writer.Audit), WithOutboxRecorder(writer.Outbox), WithAuthorizer(allow{})))
	verifier := must(workloadauth.NewVerifier(credentials, workloads, nil, testVerifier{&world{store: store}}))
	server := must(api.New(&config.Config{Port: ptr(0), ExternalURL: "https://example.com"}, "test", logging.NewMockLogger(),
		api.WithRoutes(pools.NewController(service), NewController(enrolments)), api.WithVerifier(verifier)))
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, api.BasePath+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		return rec
	}
	call := func(method, path, token, body string, status int) map[string]any {
		t.Helper()
		rec := request(method, path, token, body)
		require.Equal(t, status, rec.Code, "%s %s: %s", method, path, rec.Body)
		if status >= 400 {
			return nil
		}
		var out struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.Data
	}
	const create = `{"display_name":"West Coast","sandbox_provider":"exe.dev"}`
	call("POST", "/worker-pools", "", create, 401)
	pool := call("POST", "/worker-pools", "ada", create, 201)
	poolID := pool["id"].(string)
	require.True(t, id.Valid("wpl", poolID))
	path := "/worker-pools/" + poolID
	call("POST", "/worker-pools", "ada", create, 409)
	_, err := repo.GetWorkerPool(ctx, id.New("org"), poolID)
	require.ErrorIs(t, err, runner.ErrNotFound)
	call("PATCH", path, "ada", `{"display_name":"West"}`, 200)
	got := call("GET", path, "ada", "", 200)
	assert.Equal(t, "West", got["display_name"])
	assert.Equal(t, "west-coast", got["slug"])
	assert.Equal(t, "exe.dev", got["sandbox_provider"])

	enrol := func() string {
		t.Helper()
		issued := call("POST", path+"/enrolments", "ada", "", 201)
		body := `{"token":"` + issued["token"].(string) + `"}`
		result := call("POST", "/worker/enrolments/redeem", "", body, 201)
		assert.Equal(t, poolID, result["worker_pool_id"])
		call("POST", "/worker/enrolments/redeem", "", body, 409)
		return result["workload_token"].(string)
	}
	first, second := enrol(), enrol()

	list := func() []any {
		t.Helper()
		rec := request("GET", path+"/workers", "ada", "")
		require.Equal(t, 200, rec.Code, rec.Body)
		var out struct{ Data []any }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.Data
	}
	listed := list()
	require.Len(t, listed, 2)
	assert.Equal(t, false, listed[0].(map[string]any)["online"])
	assert.Nil(t, listed[0].(map[string]any)["last_report_at"])
	reporting := listed[1].(map[string]any)["id"].(string)
	require.NoError(t, inboxes.RecordHeartbeat(ctx, runner.Recipient{OrganizationID: org, PrincipalID: reporting}, runner.Heartbeat{
		WorkerVersion: "1.2.3", Contracts: map[string][]int32{runner.WorkAvailable: {1}}, FreeSlots: ptr(int32(2)),
		Outbound: "blocked", ModelCredentials: &[]string{"openai"},
	}))
	top := list()[0].(map[string]any)
	assert.Equal(t, reporting, top["id"], "online workers come first")
	assert.Equal(t, true, top["online"])
	assert.Equal(t, true, top["runs_sessions"])
	assert.Equal(t, "1.2.3", top["version"])
	assert.Equal(t, "blocked", top["outbound"])
	assert.Equal(t, []any{"openai"}, top["model_credentials"])
	assert.EqualValues(t, 2, top["free_slots"])

	require.NoError(t, inboxes.RecordModels(ctx, runner.Recipient{OrganizationID: org, PrincipalID: reporting}, []runner.CredentialModels{
		{Credential: "openai", Models: []string{"openai/gpt-6.1-sol"}},
	}))
	models := request("GET", path+"/models", "ada", "")
	require.Equal(t, 200, models.Code, models.Body)
	assert.JSONEq(t, `[{"credential":"openai","models":["openai/gpt-6.1-sol"]}]`, dataOf(t, models))
	const renew = "/worker/credentials/renew"
	// Simultaneous retries must produce only one successor.
	responses := make(chan *httptest.ResponseRecorder, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			responses <- request("POST", renew, first, "")
		}()
	}
	close(start)
	winner, retry := <-responses, <-responses
	if winner.Code == 409 {
		winner, retry = retry, winner
	}
	require.Equal(t, 200, winner.Code)
	require.Equal(t, 409, retry.Code)
	var result api.Response[Renewed]
	require.NoError(t, json.Unmarshal(winner.Body.Bytes(), &result))
	require.NotNil(t, result.Data.WorkloadToken)
	rotated := *result.Data.WorkloadToken
	call("POST", path+"/archive", "ada", "", 200)
	call("POST", path+"/enrolments", "ada", "", 409)
	assert.Empty(t, list(), "archiving revokes the workers")
	assert.Empty(t, call("GET", "/worker-pools", "ada", "", 200)["items"])
	assert.Len(t, call("GET", "/worker-pools?include_archived=true", "ada", "", 200)["items"], 1)
	call("POST", path+"/restore", "ada", "", 200)
	for _, token := range []string{first, rotated, second} {
		call("POST", renew, token, "", 401)
	}
	call("POST", renew, enrol(), "", 200)
}

// dataOf returns the data of a successful answer, as JSON.
func dataOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct{ Data json.RawMessage }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return string(out.Data)
}

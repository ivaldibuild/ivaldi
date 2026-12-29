package sessions_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/sessions"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/provenance"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/sessionapi"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

type activeTeams struct{}

func (activeTeams) IsActiveTeam(context.Context, string, string) (bool, error) { return true, nil }

// fakeProvider is a repository whose only branches are main and the pushed
// one, which holds commits.
type fakeProvider struct {
	pushed  string
	commits []string
	opened  []vcs.PullRequestInput
	err     error
	number  int // of the pull requests it opens
	state   vcs.PullRequestState
}

func (f *fakeProvider) PullRequest(context.Context, vcs.Endpoint, vcs.Repository, int) (vcs.PullRequestState, error) {
	return f.state, f.err
}

func (f *fakeProvider) Branch(_ context.Context, _ vcs.Endpoint, _ vcs.Repository, name string) (string, error) {
	if name != "main" && name != f.pushed {
		return "", vcs.ErrNotFound
	}
	return "head-of-" + name, nil
}

func (f *fakeProvider) Compare(_ context.Context, _ vcs.Endpoint, _ vcs.Repository, from, to string) (vcs.Comparison, error) {
	if from != "main" || to != "head-of-"+f.pushed {
		return vcs.Comparison{}, vcs.ErrNotFound
	}
	var out vcs.Comparison
	for _, sha := range f.commits {
		out.Added = append(out.Added, vcs.Commit{SHA: sha})
	}
	return out, nil
}

func (f *fakeProvider) OpenPullRequest(_ context.Context, at vcs.Endpoint, repo vcs.Repository, in vcs.PullRequestInput) (vcs.PullRequest, error) {
	if f.err != nil {
		return vcs.PullRequest{}, f.err
	}
	f.opened = append(f.opened, in)
	return vcs.PullRequest{Number: f.number, URL: fmt.Sprintf("https://github.com/%s/pull/%d", repo.FullName, f.number), Base: in.Base}, nil
}

type toolFixture struct {
	service        *sessions.Service
	provider       *fakeProvider
	db             *gorm.DB
	person, worker identity.Caller
	items          workitem.WorkItemRepository
	itemID         string
	agentID        string
	claim          func() *w.ClaimedSession
	changes        provenance.ChangeService
	// start starts and claims a Session of an Agent with the tools.
	start func(tools ...string) *o.Session
	// claimed is what the worker was given for the last one.
	claimed *w.ClaimedSession
}

func testTools(t *testing.T, f toolFixture) {
	ctx := t.Context()
	org := f.person.OrganizationID
	item := must(f.items.GetWorkItem(ctx, org, f.itemID))
	criterion := must(item.AddCriterion("The build passes"))
	require.NoError(t, item.ChangeStatus(workitem.StatusInProgress, ""))
	require.NoError(t, f.items.UpdateWorkItem(ctx, item))

	session := func(run *o.Session) identity.Caller {
		return identity.Caller{OrganizationID: org, Actor: identity.Actor{Kind: identity.ActorAgentSession, PrincipalID: run.PrincipalID, SessionID: run.ID}}
	}
	pull := sessionapi.PullRequestInput{Title: "Fix the build", Body: "It passes now."}

	// Nobody but the Session itself may call its tools, and only those its
	// Agent lists.
	limited := f.start(sessionapi.ToolGetWorkItem)
	run := f.start(sessionapi.ToolGetWorkItem, sessionapi.ToolUpdatePlan, sessionapi.ToolProposeCriterionMet, sessionapi.ToolOpenPullRequest)
	for name, who := range map[string]identity.Caller{"a person": f.person, "its worker": f.worker, "another Session": session(limited)} {
		_, err := f.service.OpenPullRequest(ctx, who, run.ID, pull)
		require.ErrorIs(t, err, authorization.ErrDenied, name)
	}
	_, err := f.service.OpenPullRequest(ctx, session(limited), limited.ID, pull)
	require.ErrorIs(t, err, sessions.ErrToolNotAllowed)
	require.Equal(t, []string{sessionapi.ToolGetWorkItem}, must(f.service.Get(ctx, session(limited), limited.ID)).Tools)

	who := session(run)
	require.Equal(t, criterion.ID, must(f.service.WorkItem(ctx, who, run.ID)).AcceptanceCriteria[0].ID)
	must(f.service.UpdatePlan(ctx, who, run.ID, sessionapi.Plan{Plan: "- [x] Find the cause"}))
	proposed := must(f.service.ProposeCriterionMet(ctx, who, run.ID, criterion.ID, sessionapi.CriterionProposal{Kind: "check", Reference: "make: ok"})).AcceptanceCriteria[0]
	require.False(t, proposed.Met)
	require.Equal(t, run.ID, proposed.Proposal.SessionID)
	require.Equal(t, run.PrincipalID, proposed.Proposal.ProposedByPrincipalID)

	// Nothing is opened until the branch is pushed with commits of its own.
	_, err = f.service.OpenPullRequest(ctx, who, run.ID, pull)
	require.ErrorContains(t, err, "not pushed")
	f.provider.pushed = run.Branch
	_, err = f.service.OpenPullRequest(ctx, who, run.ID, pull)
	require.ErrorContains(t, err, "no commits")
	_, err = f.service.OpenPullRequest(ctx, who, run.ID, sessionapi.PullRequestInput{Title: "x", Repository: "acme/other"})
	require.ErrorContains(t, err, "acme/api")
	f.provider.commits = []string{"aaaaaaa1", "aaaaaaa2"}
	f.provider.err = vcs.ErrUnauthorized
	_, err = f.service.OpenPullRequest(ctx, who, run.ID, pull)
	require.ErrorIs(t, err, vcs.ErrUnauthorized)
	require.Equal(t, workitem.StatusInProgress, must(f.items.GetWorkItem(ctx, org, f.itemID)).Status())
	f.provider.err = nil

	opened := must(f.service.OpenPullRequest(ctx, who, run.ID, pull))
	require.Equal(t, vcs.PullRequestInput{Head: run.Branch, Base: "main", Title: pull.Title, Body: pull.Body}, f.provider.opened[0])
	change := must(f.changes.GetChange(ctx, f.person.Actor, org, opened.ChangeID))
	require.Equal(t, f.provider.commits, change.CommitSHAs())
	require.Equal(t, run.ID, *change.SessionID())
	require.Equal(t, f.itemID, *change.WorkItemID())
	require.Equal(t, opened.URL, *change.ExternalRef())
	require.Equal(t, workitem.StatusInReview, must(f.items.GetWorkItem(ctx, org, f.itemID)).Status())

	// A retry changes nothing, and a later commit gets a Change of its own.
	require.Equal(t, opened.ChangeID, must(f.service.OpenPullRequest(ctx, who, run.ID, pull)).ChangeID)
	f.provider.commits = append(f.provider.commits, "aaaaaaa3")
	again := must(f.service.OpenPullRequest(ctx, who, run.ID, pull))
	require.Equal(t, []string{"aaaaaaa3"}, again.Commits)
	require.NotEqual(t, opened.ChangeID, again.ChangeID)

	var kinds []string
	events, _, err := f.service.Events(ctx, f.person, run.ID, 0, 100)
	require.NoError(t, err)
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	require.Equal(t, []string{"status_changed", "status_changed", "plan_updated", "pull_request", "pull_request"}, kinds)
	var audits int64
	require.NoError(t, f.db.Table("audit.records").Where("actor_session_id = ? AND decision_id IS NOT NULL", run.ID).Count(&audits).Error)
	require.EqualValues(t, 7, audits, "the read, the plan, the proposal, two Changes and two pull request calls")

	must(f.service.Cancel(ctx, f.person, run.ID))
	must(f.service.Cancel(ctx, f.person, limited.ID))
	_, err = f.service.OpenPullRequest(ctx, who, run.ID, pull)
	require.ErrorIs(t, err, o.ErrConflict)
}

// testQuestions runs a Session that asks a person. upgrade makes its worker
// one that takes answers, and lastMessage reads what the worker was sent.
func testQuestions(t *testing.T, f toolFixture, upgrade func(), lastMessage func() w.Message) {
	ctx := t.Context()
	run := f.start(sessionapi.ToolAskQuestion)
	who := identity.Caller{OrganizationID: f.person.OrganizationID, Actor: identity.Actor{Kind: identity.ActorAgentSession, PrincipalID: run.PrincipalID, SessionID: run.ID}}
	question := sessionapi.QuestionInput{Question: "Which colour?", Choices: []string{"Red", "Blue"}}
	open := func() *w.OpenQuestion {
		return must(f.service.Statuses(ctx, f.worker, []string{run.ID})).Sessions[0].Question
	}
	sequence := int64(0)
	resume := func(questionID string) {
		t.Helper()
		sequence++
		body := must(json.Marshal(map[string]string{"status": "running", "question_id": questionID}))
		must(f.service.Upload(ctx, f.worker, run.ID, w.EventBatch{Events: []w.WorkerEvent{{Kind: "status_changed", Body: body, OccurredAt: time.Now(), Sequence: sequence}}}))
	}

	_, err := f.service.AskQuestion(ctx, who, run.ID, question)
	require.ErrorIs(t, err, sessions.ErrCannotWait)
	upgrade()
	_, err = f.service.AskQuestion(ctx, who, run.ID, sessionapi.QuestionInput{Question: "Which?", Choices: []string{"Red", "Red"}})
	require.ErrorIs(t, err, o.ErrInvalid)
	require.Nil(t, open())

	// The worker has not reported yet that the harness started.
	first := must(f.service.AskQuestion(ctx, who, run.ID, question))
	require.Equal(t, first.QuestionID, open().ID)
	_, err = f.service.AskQuestion(ctx, who, run.ID, question)
	require.ErrorIs(t, err, o.ErrQuestionOpen)
	resume("")
	waiting := must(f.service.Get(ctx, f.person, run.ID))
	require.Equal(t, o.Waiting, waiting.Status)
	require.Equal(t, question.Choices, waiting.Question.Choices)

	// The Session waits on until the harness has the answer.
	must(f.service.Steer(ctx, f.person, run.ID, "Blue"))
	message := lastMessage()
	require.Equal(t, "answer", message.Type)
	var control w.Control
	require.NoError(t, json.Unmarshal(message.Body, &control))
	require.Equal(t, w.Control{SessionID: run.ID, Message: "Blue", QuestionID: first.QuestionID}, control)
	require.Equal(t, first.QuestionID, open().ID)
	must(f.service.Steer(ctx, f.person, run.ID, "Light blue"))
	require.Equal(t, "steer", lastMessage().Type)

	// The next question can overtake the worker's report about the last one.
	second := must(f.service.AskQuestion(ctx, who, run.ID, sessionapi.QuestionInput{Question: "How light?"}))
	resume(first.QuestionID)
	require.Equal(t, second.QuestionID, open().ID)
	must(f.service.Steer(ctx, f.person, run.ID, "Very"))
	resume(second.QuestionID)
	require.Nil(t, open())
	require.Equal(t, o.Running, must(f.service.Get(ctx, f.person, run.ID)).Status)

	var kinds []string
	events, _, err := f.service.Events(ctx, f.person, run.ID, 0, 100)
	require.NoError(t, err)
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	require.Equal(t, []string{
		"status_changed", "status_changed", "status_changed", // queued, provisioning, running
		"question", "status_changed", "steer", "steer", "status_changed",
		"question", "status_changed", "steer", "status_changed",
	}, kinds)
	must(f.service.Cancel(ctx, f.person, run.ID))
}

// testPlans runs a Session that proposes a plan first. upgrade makes its
// worker one that waits for the decision.
func testPlans(t *testing.T, f toolFixture, upgrade func(), lastMessage func() w.Message) {
	ctx := t.Context()
	run := f.start(sessionapi.ToolOpenPullRequest) // sets the Agent's tools
	must(f.service.Cancel(ctx, f.person, run.ID))
	in := o.StartSessionInput{AgentID: f.agentID, Mode: o.ModePlanFirst}
	_, err := f.service.Start(ctx, f.person, f.itemID, in)
	require.ErrorIs(t, err, sessions.ErrCannotPlan)
	upgrade()
	run = must(f.service.Start(ctx, f.person, f.itemID, in))
	require.Equal(t, w.ModePlanFirst, f.claim().Mode)

	who := identity.Caller{OrganizationID: f.person.OrganizationID, Actor: identity.Actor{Kind: identity.ActorAgentSession, PrincipalID: run.PrincipalID, SessionID: run.ID}}
	sequence := int64(0)
	report := func(kind string, body map[string]string) {
		t.Helper()
		sequence++
		event := w.WorkerEvent{Kind: kind, Body: must(json.Marshal(body)), OccurredAt: time.Now(), Sequence: sequence}
		must(f.service.Upload(ctx, f.worker, run.ID, w.EventBatch{Events: []w.WorkerEvent{event}}))
	}
	propose := func(plan string) *o.Question {
		t.Helper()
		report("plan_proposed", map[string]string{"plan": plan})
		waiting := must(f.service.Get(ctx, f.person, run.ID))
		require.Equal(t, o.Waiting, waiting.Status)
		require.Equal(t, plan, waiting.Question.Text)
		status := must(f.service.Statuses(ctx, f.worker, []string{run.ID})).Sessions[0]
		require.Equal(t, w.OpenQuestion{ID: waiting.Question.ID, Plan: true, AnswerBy: waiting.Question.AnswerBy}, *status.Question)
		return waiting.Question
	}
	decision := func() (control w.Control) {
		t.Helper()
		message := lastMessage()
		require.Equal(t, "answer", message.Type)
		require.EqualValues(t, 2, message.ContractVersion)
		require.NoError(t, json.Unmarshal(message.Body, &control))
		return control
	}

	report("status_changed", map[string]string{"status": "running"})
	first := propose("Rewrite it")
	_, err = f.service.OpenPullRequest(ctx, who, run.ID, sessionapi.PullRequestInput{Title: "x"})
	require.ErrorIs(t, err, sessions.ErrPlanNotApproved)

	// A message asks for changes, and never approves.
	must(f.service.Steer(ctx, f.person, run.ID, "Fix it instead"))
	require.Equal(t, w.Control{SessionID: run.ID, Message: "Fix it instead", QuestionID: first.ID, Decision: w.PlanChangesRequested}, decision())
	report("status_changed", map[string]string{"status": "running", "question_id": first.ID})
	require.Equal(t, o.Running, must(f.service.Get(ctx, f.person, run.ID)).Status)

	// A plan revised before anyone decided replaces the one that waits, which
	// can no longer be approved.
	second := propose("Fix it")
	third := propose("Fix it well")
	require.Equal(t, second.AnswerBy, third.AnswerBy)
	_, err = f.service.ApprovePlan(ctx, f.person, run.ID, second.ID)
	require.ErrorIs(t, err, o.ErrPlanChanged)
	_, err = f.service.ApprovePlan(ctx, who, run.ID, third.ID)
	require.ErrorIs(t, err, authorization.ErrDenied)
	require.NotNil(t, must(f.service.ApprovePlan(ctx, f.person, run.ID, third.ID)).PlanApprovedAt)
	require.Equal(t, w.Control{SessionID: run.ID, QuestionID: third.ID, Decision: w.PlanApproved}, decision())

	// The harness was still revising it when the approval was on its way.
	report("plan_proposed", map[string]string{"plan": "Fix it better"})
	report("status_changed", map[string]string{"status": "running", "question_id": third.ID})
	approved := must(f.service.Get(ctx, f.person, run.ID))
	require.Equal(t, o.Running, approved.Status)
	require.Equal(t, "Fix it well", approved.Question.Text)

	_, err = f.service.OpenPullRequest(ctx, who, run.ID, sessionapi.PullRequestInput{Title: "x"})
	require.NotErrorIs(t, err, sessions.ErrPlanNotApproved)
	var kinds []string
	events, _, err := f.service.Events(ctx, f.person, run.ID, 0, 100)
	require.NoError(t, err)
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	require.Equal(t, []string{
		"status_changed", "status_changed", "status_changed", // queued, provisioning, running
		"plan_proposed", "status_changed", "steer", "status_changed",
		"plan_proposed", "status_changed", "plan_proposed", "plan_approved", "status_changed",
	}, kinds)
	must(f.service.Cancel(ctx, f.person, run.ID))
}

// testPullRequestOutcomes follows the pull request that testTools left in
// review, whose Session has ended, and then one of a Session still running.
func testPullRequestOutcomes(t *testing.T, f *toolFixture, sourceID string, lastMessage func() w.Message) {
	ctx := t.Context()
	org := f.person.OrganizationID
	require.EqualValues(t, 7, f.provider.number)
	item := func() *workitem.WorkItem { return must(f.items.GetWorkItem(ctx, org, f.itemID)) }
	outcomes := func() (n int64) {
		require.NoError(t, f.db.Table("outbox.events").Where("type = ?", o.SessionPullRequestChanged{}.EventName()).Count(&n).Error)
		return n
	}
	changed := func(status vcs.PullRequestStatus, landed ...string) {
		t.Helper()
		f.provider.state = vcs.PullRequestState{Status: status, Title: "Fix the build", Landed: landed}
		require.NoError(t, f.service.PullRequestChanged(ctx, org, sourceID, f.provider.number))
	}

	f.provider.err = vcs.ErrUnavailable
	require.NoError(t, f.service.PullRequestChanged(ctx, org, sourceID, 99), "no Session opened it")
	require.ErrorIs(t, f.service.PullRequestChanged(ctx, org, sourceID, 7), vcs.ErrUnavailable)
	f.provider.err = nil
	changed(vcs.PullRequestOpen)
	require.Zero(t, outcomes())

	changed(vcs.PullRequestClosed)
	require.Equal(t, workitem.StatusReady, item().Status())
	changed(vcs.PullRequestOpen)
	require.Equal(t, workitem.StatusInReview, item().Status())

	// A criterion is left to confirm, so the item stays in review. The squashed
	// commit is traced to the Session, whether or not CI records it too.
	changed(vcs.PullRequestMerged, "bbbbbbb1")
	changed(vcs.PullRequestMerged, "bbbbbbb1")
	require.Equal(t, workitem.StatusInReview, item().Status())
	require.EqualValues(t, 3, outcomes())
	fromCI := must(f.changes.RecordChange(ctx, f.person.Actor, provenance.RecordChangeInput{OrganizationID: org, SourceID: sourceID, Title: "CI", CommitSHAs: []string{"bbbbbbb1"}}))
	require.Nil(t, fromCI.CreatedByPrincipalID())
	var opener string
	require.NoError(t, f.db.Table("orchestration.session_pull_requests").Where("number = 7").Pluck("session_id", &opener).Error)
	require.Equal(t, opener, *fromCI.SessionID())
	log, _, err := f.service.Events(ctx, f.person, opener, 0, 100)
	require.NoError(t, err)
	require.Equal(t, "pull_request_changed", log[len(log)-1].Kind)

	run := f.start(sessionapi.ToolOpenPullRequest)
	require.Len(t, f.claimed.PullRequests, 1)
	require.Equal(t, "merged", f.claimed.PullRequests[0].Status)
	f.provider.number, f.provider.pushed, f.provider.commits = 8, run.Branch, []string{"ccccccc1"}
	who := identity.Caller{OrganizationID: org, Actor: identity.Actor{Kind: identity.ActorAgentSession, PrincipalID: run.PrincipalID, SessionID: run.ID}}
	must(f.service.OpenPullRequest(ctx, who, run.ID, sessionapi.PullRequestInput{Title: "More", Body: "More."}))
	changed(vcs.PullRequestClosed)
	require.Equal(t, workitem.StatusInProgress, item().Status())
	require.Equal(t, "steer", lastMessage().Type)
	require.Contains(t, string(lastMessage().Body), "closed without being merged")
	changed(vcs.PullRequestOpen)
	require.Equal(t, workitem.StatusInReview, item().Status())
	must(f.service.Cancel(ctx, f.person, run.ID))

	// With every criterion met, the periodic check finds a merge that no
	// webhook reported, once it is due.
	met := item()
	require.NoError(t, met.MarkCriterionMet(met.AcceptanceCriteria()[0].ID, workitem.EvidenceCheck, "make: ok", f.person.Actor.PrincipalID))
	require.NoError(t, f.items.UpdateWorkItem(ctx, met))
	f.provider.state = vcs.PullRequestState{Status: vcs.PullRequestMerged, Title: "More", Landed: []string{"ccccccc1", "ccccccc2"}}
	require.NoError(t, f.service.CheckPullRequests(ctx, logging.Nop()))
	require.Equal(t, workitem.StatusInReview, item().Status())
	require.NoError(t, f.db.Exec("UPDATE orchestration.session_pull_requests SET next_check_at = now() - interval '1 minute'").Error)
	require.NoError(t, f.service.CheckPullRequests(ctx, logging.Nop()))
	require.Equal(t, workitem.StatusDone, item().Status())
	merged := must(f.changes.ChangesForCommits(ctx, org, sourceID, []string{"ccccccc2"}))
	require.Equal(t, []string{"ccccccc2"}, merged[0].CommitSHAs(), "the other was recorded when it was opened")

	// The tests after this one start more Sessions.
	again := item()
	require.NoError(t, again.ChangeStatus(workitem.StatusOpen, ""))
	require.NoError(t, f.items.UpdateWorkItem(ctx, again))
}

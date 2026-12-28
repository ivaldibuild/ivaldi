package sessions_test

import (
	"context"
	"encoding/json"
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
	return vcs.PullRequest{Number: 7, URL: "https://github.com/" + repo.FullName + "/pull/7", Base: in.Base}, nil
}

type toolFixture struct {
	service        *sessions.Service
	provider       *fakeProvider
	db             *gorm.DB
	person, worker identity.Caller
	items          workitem.WorkItemRepository
	itemID         string
	changes        provenance.ChangeService
	// start starts and claims a Session of an Agent with the tools.
	start func(tools ...string) *o.Session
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

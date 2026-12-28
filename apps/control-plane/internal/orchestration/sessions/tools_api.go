package sessions

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/sessionapi"
)

type planRequest struct {
	SessionRequest
	Body sessionapi.Plan
}
type criterionProposalRequest struct {
	SessionRequest
	CriterionID string `path:"criterion_id"`
	Body        sessionapi.CriterionProposal
}
type questionRequest struct {
	SessionRequest
	Body sessionapi.QuestionInput
}
type pullRequestRequest struct {
	SessionRequest
	Body sessionapi.PullRequestInput
}

// toolRoutes serves Ivaldi's own tools, which the gateway offers to the
// Session's harness. Only the Session's own token may call them.
func (c *Controller) toolRoutes(h huma.API) {
	const session = "/sessions/{session_id}"
	s := c.service
	register(h, operation("get-session-work-item", http.MethodGet, session+"/work-item", "Read the calling Session's Work Item"), func(ctx context.Context, who identity.Caller, r *SessionRequest) (*workitem.WorkItemSnapshot, error) {
		return s.WorkItem(ctx, who, r.ID)
	})
	register(h, operation("update-session-plan", http.MethodPut, session+"/plan", "Report the calling Session's plan"), func(ctx context.Context, who identity.Caller, r *planRequest) (*sessionapi.Plan, error) {
		return s.UpdatePlan(ctx, who, r.ID, r.Body)
	})
	register(h, operation("propose-session-criterion-met", http.MethodPost, session+"/criteria/{criterion_id}/proposals", "Propose that an acceptance criterion of the calling Session's Work Item is met"), func(ctx context.Context, who identity.Caller, r *criterionProposalRequest) (*workitem.WorkItemSnapshot, error) {
		return s.ProposeCriterionMet(ctx, who, r.ID, r.CriterionID, r.Body)
	})
	register(h, operation("open-session-pull-request", http.MethodPost, session+"/pull-requests", "Open a pull request from the calling Session's branch"), func(ctx context.Context, who identity.Caller, r *pullRequestRequest) (*sessionapi.PullRequest, error) {
		return s.OpenPullRequest(ctx, who, r.ID, r.Body)
	})
	register(h, operation("ask-session-question", http.MethodPost, session+"/questions", "Ask a person a question and make the calling Session wait for the answer"), func(ctx context.Context, who identity.Caller, r *questionRequest) (*sessionapi.QuestionAsked, error) {
		return s.AskQuestion(ctx, who, r.ID, r.Body)
	})
}

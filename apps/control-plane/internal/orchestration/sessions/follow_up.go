package sessions

import (
	"context"
	"encoding/json"

	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// FollowUpInput is what a comment on a pull request asks for.
type FollowUpInput struct {
	Instructions string
	Background   string
	CommentURL   string
}

// FollowUp starts a Session that works further on a pull request an earlier
// Session opened, for the person who asked for it in a comment. It runs the
// same Agent on the same Sources, and continues every pull request that the
// earlier Session still has open.
//
// It must run in a transaction that holds the Work Item's lock, so that two
// comments never start two Sessions for one branch.
func (s *Service) FollowUp(ctx context.Context, who identity.Caller, pr *o.PullRequest, in FollowUpInput) (*o.Session, error) {
	previous, err := s.d.Store.Session(ctx, pr.OrganizationID, pr.CurrentSessionID, true)
	if err != nil {
		return nil, err
	}
	if !previous.Status.Terminal() || pr.Status != vcs.PullRequestOpen {
		return nil, o.ErrConflict
	}
	all, err := s.d.Store.WorkItemPullRequests(ctx, pr.OrganizationID, pr.WorkItemID)
	if err != nil {
		return nil, err
	}
	followUp := o.FollowUp{
		Continues:  []o.ContinuedPullRequest{continued(pr)},
		Background: in.Background,
		CommentURL: in.CommentURL,
	}
	taken := []*o.PullRequest{pr}
	for _, other := range all {
		sameWork := other.SessionID == pr.SessionID && other.CurrentSessionID == pr.CurrentSessionID
		if sameWork && other.SourceID != pr.SourceID && other.Status == vcs.PullRequestOpen {
			followUp.Continues = append(followUp.Continues, continued(&other))
			taken = append(taken, &other)
		}
	}
	run, err := s.start(ctx, who, pr.WorkItemID, o.StartSessionInput{
		AgentID:      previous.AgentID,
		Instructions: in.Instructions,
		Sources:      previous.Sources,
		BaseRef:      previous.BaseRef,
		// The person agreed to it when they started the earlier Session. Nobody
		// else's comment agrees to use a subscription of theirs.
		ClaudeSubscription: previous.AgentConfig.ClaudeSubscription && previous.DelegatorPrincipalID == who.Actor.PrincipalID,
	}, &followUp)
	if err != nil {
		return nil, err
	}
	for _, each := range taken {
		each.CurrentSessionID = run.ID
		if err := s.d.Store.UpdatePullRequest(ctx, each); err != nil {
			return nil, err
		}
	}
	body, err := json.Marshal(map[string]string{"session_id": run.ID, "url": pr.URL})
	if err != nil {
		return nil, err
	}
	return run, s.d.Store.AppendEvent(ctx, previous, "continued", body, clock.Now())
}

func continued(pr *o.PullRequest) o.ContinuedPullRequest {
	return o.ContinuedPullRequest{SourceID: pr.SourceID, Number: pr.Number, URL: pr.URL, Branch: pr.Branch, Base: pr.Base}
}

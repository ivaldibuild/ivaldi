// Package comments acts on what people write to Ivaldi in comments on pull
// requests, and answers there.
package comments

import (
	"context"
	"errors"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/sessions"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/transaction"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// People says whose account at a provider an account is. It never goes by an
// email address or a name.
type People interface {
	// UserByAccount returns the active User's principal ID, or iam.ErrNotFound.
	UserByAccount(ctx context.Context, organizationID string, provider vcs.ProviderKind, hostURL, externalUserID string) (string, error)
}

// Sessions starts and steers Sessions, authorizing each as the person who
// commented.
type Sessions interface {
	FollowUp(ctx context.Context, who identity.Caller, pr *o.PullRequest, in sessions.FollowUpInput) (*o.Session, error)
	SteerFrom(ctx context.Context, who identity.Caller, id, message, commentURL string) (*o.Session, error)
	// PullRequestChanged reads a pull request from its provider again.
	PullRequestChanged(ctx context.Context, organizationID, sourceID string, number int) error
}

// Store reads Sessions and the pull requests they opened.
type Store interface {
	Session(ctx context.Context, organizationID, id string, lock bool) (*o.Session, error)
	PullRequest(ctx context.Context, organizationID, sourceID string, number int, lock bool) (*o.PullRequest, error)
}

// Items locks the Work Item that a comment's work is for.
type Items interface {
	GetWorkItemForUpdate(ctx context.Context, organizationID, itemID string) (*workitem.WorkItem, error)
}

// Dependencies are all required.
type Dependencies struct {
	Tx       transaction.Transactor
	Comments o.CommentRepository
	Store    Store
	Items    Items
	People   People
	Sessions Sessions
	Replies  *Replies
}

// Service implements webhooks.CommentWatcher.
type Service struct{ d Dependencies }

func NewService(d Dependencies) (*Service, error) {
	if d.Tx == nil || d.Comments == nil || d.Store == nil || d.Items == nil || d.People == nil || d.Sessions == nil || d.Replies == nil {
		return nil, errors.New("comments: a dependency is missing")
	}
	return &Service{d}, nil
}

// CommentAdded acts on a comment that tags Ivaldi on a pull request. Whoever
// wrote it acts with their own access, and what it asks for becomes a message
// to the Session working on the pull request, or a new Session that continues
// it.
//
// An error means that trying again can help. What the person can do something
// about is answered on the pull request instead.
func (s *Service) CommentAdded(ctx context.Context, source *versioncontrol.Source, number int, c vcs.Comment) error {
	if !mentions(c.Body, s.d.Replies.tag[1:]) {
		return nil
	}
	org := source.OrganizationID()
	conn, err := s.d.Replies.connections.GetConnection(ctx, org, source.ConnectionID())
	if err != nil {
		return fmt.Errorf("read the Connection: %w", err)
	}
	if conn.CheckControlPlaneLookup() != nil {
		return nil // nothing could be read or answered
	}
	done, err := s.d.Comments.HasRequest(ctx, org, source.ID(), c.Kind, c.ExternalID)
	if err != nil || done {
		return err
	}

	person, err := s.d.People.UserByAccount(ctx, org, conn.Provider(), conn.HostURL(), c.Author.ExternalID)
	if errors.Is(err, iam.ErrNotFound) {
		return s.askToConnect(ctx, source, number, c)
	}
	if err != nil {
		return fmt.Errorf("find who wrote a comment: %w", err)
	}
	request := o.NewCommentRequest(org, source.ID(), number, c, person)

	// A merge or close that no webhook reported would start work in vain.
	if err := s.d.Sessions.PullRequestChanged(ctx, org, source.ID(), number); err != nil {
		return err
	}
	pr, err := s.d.Store.PullRequest(ctx, org, source.ID(), number, false)
	if errors.Is(err, o.ErrNotFound) {
		return s.refuse(ctx, request, "Ivaldi can only work on pull requests that one of its Sessions opened.")
	}
	if err != nil {
		return err
	}
	work, err := s.read(ctx, pr, c)
	if err != nil {
		return err
	}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error { return s.act(ctx, request, pr, work) })
	if why := refusal(err); why != "" {
		return s.refuse(ctx, request, why)
	}
	return err
}

// askToConnect tells someone who belongs to the repository, once, how Ivaldi
// gets to know them. Anyone else gets no answer, so that strangers can't make
// Ivaldi write on a public repository.
func (s *Service) askToConnect(ctx context.Context, source *versioncontrol.Source, number int, c vcs.Comment) error {
	if !c.Author.Belongs {
		return nil
	}
	told, err := s.d.Comments.ToldToConnect(ctx, source.OrganizationID(), c.Author.ExternalID)
	if err != nil || told {
		return err
	}
	request := o.NewCommentRequest(source.OrganizationID(), source.ID(), number, c, "")
	return s.record(ctx, request, fmt.Sprintf(
		"@%s Ivaldi doesn't know who you are yet. [Connect your GitHub account](%s/profile) in Ivaldi, then comment again.",
		c.Author.Login, s.d.Replies.externalURL))
}

func (s *Service) refuse(ctx context.Context, request *o.CommentRequest, why string) error {
	request.Outcome, request.SessionID = o.CommentRefused, nil
	return s.record(ctx, request, "@"+request.AuthorLogin+" "+why)
}

// record saves a comment that needs nothing but a reply.
func (s *Service) record(ctx context.Context, request *o.CommentRequest, reply string) error {
	return s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		fresh, err := s.d.Comments.InsertRequest(ctx, request)
		if err != nil || !fresh {
			return err
		}
		return s.d.Comments.InsertReply(ctx, request.Reply(reply))
	})
}

// work is what the comment asks for, read before the transaction.
type work struct {
	instructions string
	background   string
}

func (s *Service) read(ctx context.Context, pr *o.PullRequest, c vcs.Comment) (work, error) {
	at, repo, err := s.d.Replies.repository(ctx, pr.OrganizationID, pr.SourceID)
	if err != nil {
		return work{}, err
	}
	var review []vcs.Comment
	if c.Kind == vcs.CommentReview {
		if review, err = s.d.Replies.provider.ReviewComments(ctx, at, repo, pr.Number, c.ExternalID); err != nil {
			return work{}, fmt.Errorf("read a review's comments: %w", err)
		}
	}
	in := work{instructions: instructions(pr, c, review)}
	discussion, err := s.d.Replies.provider.Discussion(ctx, at, repo, pr.Number)
	if errors.Is(err, vcs.ErrUnauthorized) {
		return in, nil // the comment says enough to work on
	}
	if err != nil {
		return work{}, fmt.Errorf("read a pull request's comments: %w", err)
	}
	in.background = background(discussion, c, review)
	return in, nil
}

// act steers the Session that works on the pull request, or starts one. The
// Work Item's lock makes comments on its pull requests take turns.
func (s *Service) act(ctx context.Context, request *o.CommentRequest, pr *o.PullRequest, in work) error {
	request.Outcome = o.CommentRefused // until it is known
	fresh, err := s.d.Comments.InsertRequest(ctx, request)
	if err != nil || !fresh {
		return err
	}
	if _, err := s.d.Items.GetWorkItemForUpdate(ctx, pr.OrganizationID, pr.WorkItemID); err != nil {
		return err
	}
	if pr, err = s.d.Store.PullRequest(ctx, pr.OrganizationID, pr.SourceID, pr.Number, true); err != nil {
		return err
	}
	run, err := s.d.Store.Session(ctx, pr.OrganizationID, pr.CurrentSessionID, true)
	if err != nil {
		return err
	}
	who := identity.Caller{OrganizationID: pr.OrganizationID, Actor: identity.Actor{Kind: identity.ActorUser, PrincipalID: *request.PrincipalID}}

	var reply string
	switch {
	case !run.Status.Terminal():
		answers := run.AwaitsAnswer()
		if _, err := s.d.Sessions.SteerFrom(ctx, who, run.ID, in.instructions, request.URL); err != nil {
			if errors.Is(err, authorization.ErrDenied) {
				return errNotTheirSession
			}
			return err
		}
		request.Outcome = o.CommentPassedOn
		reply = fmt.Sprintf("The Agent is working on this pull request and will read your comment next. [Follow the Session](%s)", s.d.Replies.sessionLink(run.ID))
		if answers {
			reply = fmt.Sprintf("The Agent has your answer and goes on. [Follow the Session](%s)", s.d.Replies.sessionLink(run.ID))
		}
	case pr.Status != vcs.PullRequestOpen:
		return errNotOpen
	default:
		if run, err = s.d.Sessions.FollowUp(ctx, who, pr, sessions.FollowUpInput{
			Instructions: in.instructions,
			Background:   in.background,
			CommentURL:   request.URL,
		}); err != nil {
			return err
		}
		request.Outcome = o.CommentStarted
		reply = fmt.Sprintf("An Agent is starting on this. [Follow the Session](%s)", s.d.Replies.sessionLink(run.ID))
	}
	request.SessionID = &run.ID
	if err := s.d.Comments.UpdateRequest(ctx, request); err != nil {
		return err
	}
	return s.d.Comments.InsertReply(ctx, request.Reply(reply))
}

var (
	errNotTheirSession = errors.New("the Session is someone else's")
	errNotOpen         = errors.New("the pull request is not open")
)

// refusal says why nothing was done, for an error that only a person can do
// something about. It is empty for any other.
func refusal(err error) string {
	var invalid *o.ErrInvalidInput
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errNotTheirSession):
		return "a Session is working on this pull request, and only the person who started it or someone who manages Sessions in its Project can send it messages."
	case errors.Is(err, errNotOpen):
		return "this pull request is no longer open. Create a new Work Item in Ivaldi for more work on it."
	case errors.Is(err, authorization.ErrDenied), errors.Is(err, authorization.ErrApprovalRequired):
		return "you may not run Sessions in this Project. Someone who administers it can give you access in Ivaldi."
	case errors.Is(err, o.ErrNoWorker):
		return "no worker can take this now: none is online and free, or they need an update to continue a pull request. Try again shortly."
	case errors.Is(err, workitem.ErrAgentAccess), errors.Is(err, iam.ErrStatus):
		return "the Agent that opened this pull request can no longer work in this Project. Start a Session in Ivaldi with another one."
	case errors.Is(err, runner.ErrUnsupportedContract):
		return "the worker running the Session is too old to take messages. Update it, or stop the Session in Ivaldi."
	case errors.As(err, &invalid):
		return "Ivaldi can't start a Session: " + invalid.Message + "."
	case errors.Is(err, o.ErrConflict), errors.Is(err, workitem.ErrArchived):
		return "Ivaldi can't start a Session, because the Work Item is finished or archived, or the Project or its Sandbox Profile or Worker Pool is archived."
	default:
		return ""
	}
}

package orchestration

import (
	"context"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

func init() { id.MustRegister(CommentReply{}.Prefix(), "orchestration.CommentReply") }

// CommentOutcome is what Ivaldi did about a comment addressed to it.
type CommentOutcome string

const (
	CommentStarted      CommentOutcome = "started"       // a Session
	CommentPassedOn     CommentOutcome = "passed_on"     // to a Session that had not ended
	CommentRefused      CommentOutcome = "refused"       // and said why
	CommentNotConnected CommentOutcome = "not_connected" // the account is nobody's
)

// CommentRequest is a comment addressed to Ivaldi that it has dealt with. Its
// text is not kept: a Session has it as its instructions or in its log.
type CommentRequest struct {
	OrganizationID string
	SourceID       string
	Kind           vcs.CommentKind
	ExternalID     string
	Number         int
	Thread         string
	URL            string
	AuthorID       string
	AuthorLogin    string
	PrincipalID    *string
	Outcome        CommentOutcome
	SessionID      *string
	CreatedAt      time.Time
}

// NewCommentRequest records a comment on a pull request. principalID is empty
// when its author's account is nobody's.
func NewCommentRequest(organizationID, sourceID string, number int, c vcs.Comment, principalID string) *CommentRequest {
	return &CommentRequest{
		OrganizationID: organizationID,
		SourceID:       sourceID,
		Kind:           c.Kind,
		ExternalID:     c.ExternalID,
		Number:         number,
		Thread:         c.Thread,
		URL:            c.URL,
		AuthorID:       c.Author.ExternalID,
		AuthorLogin:    c.Author.Login,
		PrincipalID:    optional.Of(principalID),
		Outcome:        CommentNotConnected,
		CreatedAt:      clock.Now(),
	}
}

type ReplyStatus string

const (
	ReplyPending ReplyStatus = "pending"
	ReplySent    ReplyStatus = "sent"
	ReplyFailed  ReplyStatus = "failed"
)

// maxReplyAttempts spans about two hours of waiting for a provider.
const maxReplyAttempts = 12

// CommentReply is something Ivaldi says on a pull request.
type CommentReply struct {
	ID             string
	OrganizationID string
	SourceID       string
	Number         int
	Thread         string
	Body           string
	Status         ReplyStatus
	Attempts       int
	NextAttemptAt  time.Time
	Error          string
	CreatedAt      time.Time
}

func (CommentReply) Prefix() string { return "crp" }

// Reply answers where the comment is.
func (r *CommentRequest) Reply(body string) *CommentReply {
	now := clock.Now()
	return &CommentReply{
		ID:             id.New(CommentReply{}.Prefix()),
		OrganizationID: r.OrganizationID,
		SourceID:       r.SourceID,
		Number:         r.Number,
		Thread:         r.Thread,
		Body:           body,
		Status:         ReplyPending,
		NextAttemptAt:  now,
		CreatedAt:      now,
	}
}

// Attempted applies what came of sending it. final says that trying again can't
// help.
func (r *CommentReply) Attempted(err error, final bool) {
	r.Attempts++
	if err == nil {
		r.Status, r.Error = ReplySent, ""
		return
	}
	r.Error = err.Error()
	if final || r.Attempts >= maxReplyAttempts {
		r.Status = ReplyFailed
		return
	}
	r.NextAttemptAt = clock.Now().Add(min(15*time.Second<<r.Attempts, 20*time.Minute))
}

// CommentRepository keeps the comments addressed to Ivaldi and its replies.
type CommentRepository interface {
	// HasRequest reports whether the comment has been dealt with.
	HasRequest(ctx context.Context, organizationID, sourceID string, kind vcs.CommentKind, externalID string) (bool, error)
	// InsertRequest returns false when the comment has been dealt with. Until
	// its transaction ends, another insert of the same comment waits.
	InsertRequest(ctx context.Context, r *CommentRequest) (bool, error)
	UpdateRequest(ctx context.Context, r *CommentRequest) error
	// ToldToConnect reports whether the account has been asked to connect.
	ToldToConnect(ctx context.Context, organizationID, authorID string) (bool, error)
	// LatestRequest returns the last comment that a Session got, or ErrNotFound.
	LatestRequest(ctx context.Context, organizationID, sessionID string) (*CommentRequest, error)
	InsertReply(ctx context.Context, r *CommentReply) error
	UpdateReply(ctx context.Context, r *CommentReply) error
	// TakeDueReplies returns replies to send, oldest first, and makes them due
	// again at next, so that no other replica sends them too.
	TakeDueReplies(ctx context.Context, now, next time.Time, limit int) ([]CommentReply, error)
}

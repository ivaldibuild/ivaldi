package comments

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

const (
	replyInterval = 3 * time.Second
	replyBatch    = 20
	// replyLease is how long a replica has to send the replies it took.
	replyLease = 2 * time.Minute
)

// Sources and Connections say where a pull request is.
type Sources interface {
	GetSource(ctx context.Context, organizationID, sourceID string) (*versioncontrol.Source, error)
}

type Connections interface {
	GetConnection(ctx context.Context, organizationID, connectionID string) (*versioncontrol.Connection, error)
}

// Replies says on pull requests what became of the comments there. A reply is
// written in the transaction of the change it reports, and Run sends it after.
type Replies struct {
	comments    o.CommentRepository
	sources     Sources
	connections Connections
	provider    vcs.PullRequestComments
	externalURL string
	tag         string
}

// NewReplies takes the name that people tag, without its @, and the address of
// the web app.
func NewReplies(comments o.CommentRepository, sources Sources, connections Connections, provider vcs.PullRequestComments, externalURL, name string) (*Replies, error) {
	if comments == nil || sources == nil || connections == nil || provider == nil || externalURL == "" || name == "" {
		return nil, errors.New("comment replies: a dependency is missing")
	}
	return &Replies{comments: comments, sources: sources, connections: connections, provider: provider,
		externalURL: strings.TrimRight(externalURL, "/"), tag: "@" + name}, nil
}

func (r *Replies) sessionLink(id string) string { return r.externalURL + "/sessions/" + id }

// SessionChanged implements sessions.Watcher. It is quiet about a Session that
// no comment reached.
func (r *Replies) SessionChanged(ctx context.Context, run *o.Session) error {
	if run.Status != o.Waiting && !run.Status.Terminal() {
		return nil
	}
	request, err := r.comments.LatestRequest(ctx, run.OrganizationID, run.ID)
	if errors.Is(err, o.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	text := changedText(run, request.AuthorLogin, r.sessionLink(run.ID), r.tag)
	if text == "" {
		return nil
	}
	return r.comments.InsertReply(ctx, request.Reply(text))
}

// Run sends replies until ctx ends.
func (r *Replies) Run(ctx context.Context, logger logging.Logger) error {
	ticker := time.NewTicker(replyInterval)
	defer ticker.Stop()
	for {
		if err := r.Send(ctx, logger); err != nil && ctx.Err() == nil {
			logger.Warn("send replies to comments", logging.F("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Send sends the replies that are due. When Ivaldi stops between sending one
// and recording that, it is sent twice.
func (r *Replies) Send(ctx context.Context, logger logging.Logger) error {
	now := clock.Now()
	due, err := r.comments.TakeDueReplies(ctx, now, now.Add(replyLease), replyBatch)
	if err != nil {
		return err
	}
	for _, reply := range due {
		err := r.send(ctx, &reply)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		final := errors.Is(err, vcs.ErrNotFound) || errors.Is(err, vcs.ErrUnauthorized) ||
			errors.Is(err, versioncontrol.ErrNotFound) || errors.Is(err, versioncontrol.ErrLookupInDataPlane)
		reply.Attempted(err, final)
		if reply.Status == o.ReplyFailed {
			logger.Warn("a reply to a comment was not sent", logging.F("source_id", reply.SourceID),
				logging.F("pull_request", reply.Number), logging.F("error", reply.Error))
		}
		if err := r.comments.UpdateReply(ctx, &reply); err != nil {
			return err
		}
	}
	return nil
}

func (r *Replies) send(ctx context.Context, reply *o.CommentReply) error {
	at, repo, err := r.repository(ctx, reply.OrganizationID, reply.SourceID)
	if err != nil {
		return err
	}
	err = r.provider.Reply(ctx, at, repo, reply.Number, reply.Thread, reply.Body)
	if errors.Is(err, vcs.ErrNotFound) && reply.Thread != "" {
		// The comment was deleted, but the pull request is there.
		err = r.provider.Reply(ctx, at, repo, reply.Number, "", reply.Body)
	}
	return err
}

func (r *Replies) repository(ctx context.Context, org, sourceID string) (vcs.Endpoint, vcs.Repository, error) {
	src, err := r.sources.GetSource(ctx, org, sourceID)
	if err != nil {
		return vcs.Endpoint{}, vcs.Repository{}, fmt.Errorf("read the Source: %w", err)
	}
	conn, err := r.connections.GetConnection(ctx, org, src.ConnectionID())
	if err != nil {
		return vcs.Endpoint{}, vcs.Repository{}, fmt.Errorf("read the Connection: %w", err)
	}
	if err := conn.CheckControlPlaneLookup(); err != nil {
		return vcs.Endpoint{}, vcs.Repository{}, err
	}
	return conn.Endpoint(), src.Repository(conn), nil
}

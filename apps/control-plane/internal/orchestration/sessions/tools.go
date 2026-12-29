package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/provenance"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
	"github.com/ivaldibuild/ivaldi/pkg/sessionapi"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// maxChangeCommits is how many commits one Change may hold.
const maxChangeCommits = 100

// ErrToolNotAllowed means that the Agent's configuration does not list the
// tool.
var ErrToolNotAllowed = errors.New("the Agent's configuration does not allow this tool")

// WorkItems reads a Session's Work Item and records its proposals, authorizing
// each as the Session. workitem.WorkItemService implements it.
type WorkItems interface {
	GetWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string) (*workitem.WorkItem, error)
	ProposeCriterionMet(ctx context.Context, actor identity.Actor, organizationID, itemID, criterionID string, kind workitem.EvidenceKind, reference string) (*workitem.WorkItem, error)
}

// Changes records the commits a Session's pull requests hold.
// provenance.ChangeService implements it.
type Changes interface {
	provenance.Lookup
	RecordChange(ctx context.Context, actor identity.Actor, in provenance.RecordChangeInput) (*provenance.Change, error)
}

// PullRequests compares, opens, and reads pull requests at the provider.
type PullRequests interface {
	vcs.PullRequests
	Compare(ctx context.Context, at vcs.Endpoint, repo vcs.Repository, from, to string) (vcs.Comparison, error)
}

// calling returns the Session that is calling one of its own tools. Nobody
// else may call them, whatever they are allowed to do in the Project.
func (s *Service) calling(ctx context.Context, who identity.Caller, id, tool string) (*o.Session, error) {
	if !who.Actor.IsAgent() || who.Actor.SessionID != id {
		return nil, authorization.ErrDenied
	}
	run, err := s.d.Store.Session(ctx, who.OrganizationID, id, false)
	if err != nil {
		return nil, err
	}
	if run.PrincipalID != who.Actor.PrincipalID {
		return nil, authorization.ErrDenied
	}
	if run.Status.Terminal() {
		return nil, o.ErrConflict
	}
	if !slices.Contains(run.AgentConfig.Tools, tool) {
		return nil, ErrToolNotAllowed
	}
	if run.Planning() && (tool == sessionapi.ToolOpenPullRequest || tool == sessionapi.ToolProposeCriterionMet) {
		return nil, ErrPlanNotApproved
	}
	return run, nil
}

// WorkItem reads the Session's Work Item, with its acceptance criteria.
func (s *Service) WorkItem(ctx context.Context, who identity.Caller, id string) (*workitem.WorkItemSnapshot, error) {
	run, err := s.calling(ctx, who, id, sessionapi.ToolGetWorkItem)
	if err != nil {
		return nil, err
	}
	w, err := s.d.WorkItems.GetWorkItem(ctx, who.Actor, run.OrganizationID, run.WorkItemID)
	if err != nil {
		return nil, err
	}
	if ctx, err = s.allow(ctx, who, run.ProjectID, workitem.PermissionWorkItemRead, "session.read_work_item"); err != nil {
		return nil, err
	}
	err = s.d.Writer.AuditRecord(ctx, audit.Event{
		Type:           "session.work_item_read",
		Actor:          who.Actor,
		OrganizationID: run.OrganizationID,
		ResourceID:     run.ID,
	})
	if err != nil {
		return nil, err
	}
	snapshot := w.Snapshot()
	return &snapshot, nil
}

// UpdatePlan records the Session's plan in its log.
func (s *Service) UpdatePlan(ctx context.Context, who identity.Caller, id string, in sessionapi.Plan) (*sessionapi.Plan, error) {
	run, err := s.calling(ctx, who, id, sessionapi.ToolUpdatePlan)
	if err != nil {
		return nil, err
	}
	if ctx, err = s.allow(ctx, who, run.ProjectID, o.PermissionSessionCreate, "session.update_plan"); err != nil {
		return nil, err
	}
	err = s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		return s.recordTool(ctx, who, id, "plan_updated", "session.plan_updated", in)
	})
	if err != nil {
		return nil, err
	}
	return &in, nil
}

// recordTool adds what a tool did to the Session's log and to the audit
// records. It locks the Session, so nothing is added once it has ended.
func (s *Service) recordTool(ctx context.Context, who identity.Caller, id, kind, auditType string, what any) error {
	run, err := s.d.Store.Session(ctx, who.OrganizationID, id, true)
	if err != nil {
		return err
	}
	if run.Status.Terminal() {
		return o.ErrConflict
	}
	body, err := json.Marshal(what)
	if err != nil {
		return err
	}
	if err := s.d.Store.AppendEvent(ctx, run, kind, body, clock.Now()); err != nil {
		return err
	}
	return s.d.Writer.AuditRecord(ctx, audit.Event{
		Type:           auditType,
		Actor:          who.Actor,
		OrganizationID: run.OrganizationID,
		ResourceID:     run.ID,
		After:          what,
	})
}

// ProposeCriterionMet records on the Work Item that the Session claims a
// criterion is met. A person confirms it.
func (s *Service) ProposeCriterionMet(ctx context.Context, who identity.Caller, id, criterionID string, in sessionapi.CriterionProposal) (*workitem.WorkItemSnapshot, error) {
	run, err := s.calling(ctx, who, id, sessionapi.ToolProposeCriterionMet)
	if err != nil {
		return nil, err
	}
	w, err := s.d.WorkItems.ProposeCriterionMet(ctx, who.Actor, run.OrganizationID, run.WorkItemID, criterionID, workitem.EvidenceKind(in.Kind), in.Reference)
	if err != nil {
		return nil, err
	}
	snapshot := w.Snapshot()
	return &snapshot, nil
}

// repository is where a Session opens a pull request.
type repository struct {
	source   *versioncontrol.Source
	endpoint vcs.Endpoint
	vcs.Repository
}

// repository finds one of the Session's own Sources by name or ID.
func (s *Service) repository(ctx context.Context, run *o.Session, name string) (*repository, error) {
	var names []string
	for _, id := range run.Sources {
		src, err := s.source(ctx, run, id)
		if err != nil {
			return nil, err
		}
		names = append(names, src.FullName())
		if name != src.ID() && !strings.EqualFold(name, src.FullName()) && (name != "" || len(run.Sources) > 1) {
			continue
		}
		conn, err := s.d.Connections.GetConnection(ctx, run.OrganizationID, src.ConnectionID())
		if err != nil {
			return nil, err
		}
		if err := conn.CheckControlPlaneLookup(); err != nil {
			return nil, err
		}
		return repositoryOf(src, conn), nil
	}
	if len(names) == 0 {
		return nil, o.NewErrInvalidInput("this Session has no repository")
	}
	return nil, o.NewErrInvalidInput("name one of the Session's repositories: " + strings.Join(names, ", "))
}

func repositoryOf(src *versioncontrol.Source, conn *versioncontrol.Connection) *repository {
	return &repository{
		source:   src,
		endpoint: conn.Endpoint(),
		Repository: vcs.Repository{
			Provider:      conn.Provider(),
			HostURL:       conn.HostURL(),
			ExternalID:    src.ExternalRepositoryID(),
			FullName:      src.FullName(),
			DefaultBranch: src.DefaultBranch(),
		},
	}
}

// OpenPullRequest opens a pull request from the Session's branch, records its
// commits as a Change, and moves the Work Item to in_review. Calling it again
// returns the open pull request, and records the commits pushed since.
//
// The provider is called outside the transaction, so a slow answer never
// blocks the Session's lease or a person stopping it. If recording fails after
// the pull request was opened, the next call finds it and records it.
func (s *Service) OpenPullRequest(ctx context.Context, who identity.Caller, id string, in sessionapi.PullRequestInput) (*sessionapi.PullRequest, error) {
	run, err := s.calling(ctx, who, id, sessionapi.ToolOpenPullRequest)
	if err != nil {
		return nil, err
	}
	if s.d.PullRequests == nil {
		return nil, vcs.ErrUnsupportedProvider
	}
	repo, err := s.repository(ctx, run, in.Repository)
	if err != nil {
		return nil, err
	}
	// Both are asked before the pull request is opened, because opening one
	// cannot be rolled back.
	if _, err := s.allow(ctx, who, repo.source.ID(), provenance.PermissionChangeRecord, "session.open_pull_request"); err != nil {
		return nil, err
	}
	ctx, err = s.allow(ctx, who, run.ProjectID, o.PermissionSessionCreate, "session.open_pull_request")
	if err != nil {
		return nil, err
	}

	base, commits, err := s.branchCommits(ctx, run, repo)
	if err != nil {
		return nil, err
	}
	recorded, err := s.d.Changes.ChangesForCommits(ctx, run.OrganizationID, repo.source.ID(), commits)
	if err != nil {
		return nil, err
	}
	unrecorded := withoutRecorded(commits, recorded)
	if len(unrecorded) > maxChangeCommits {
		return nil, o.NewErrInvalidInput(fmt.Sprintf("the branch has %d commits, and a pull request may have at most %d", len(unrecorded), maxChangeCommits))
	}
	opened, err := s.d.PullRequests.OpenPullRequest(ctx, repo.endpoint, repo.Repository, vcs.PullRequestInput{
		Head:  run.Branch,
		Base:  base,
		Title: in.Title,
		Body:  in.Body,
	})
	if err != nil {
		return nil, err
	}

	result := &sessionapi.PullRequest{
		URL:      opened.URL,
		Number:   opened.Number,
		Base:     opened.Base,
		SourceID: repo.source.ID(),
		Commits:  unrecorded,
	}
	if len(unrecorded) == 0 {
		result.ChangeID = recorded[0].ID()
		if slices.ContainsFunc(recorded, func(c *provenance.Change) bool { return records(c, run, opened.URL) }) {
			return result, nil // an earlier call recorded everything
		}
	}
	if err := s.recordPullRequest(ctx, who, run, in.Title, result); err != nil {
		return nil, err
	}
	return result, nil
}

// branchCommits returns the branch a pull request goes to, and the commits
// that the Session's branch adds to what the Session started from. A base ref
// that is not a branch, such as a tag, has no pull requests of its own, so the
// pull request goes to the default branch.
func (s *Service) branchCommits(ctx context.Context, run *o.Session, repo *repository) (string, []string, error) {
	head, err := s.d.PullRequests.Branch(ctx, repo.endpoint, repo.Repository, run.Branch)
	if errors.Is(err, vcs.ErrNotFound) {
		return "", nil, o.NewErrInvalidInput(fmt.Sprintf("branch %s is not pushed yet: commit your work and run git push origin HEAD first", run.Branch))
	}
	if err != nil {
		return "", nil, err
	}

	base, from := repo.DefaultBranch, repo.DefaultBranch
	if run.BaseRef != "HEAD" {
		from = strings.TrimPrefix(run.BaseRef, "refs/heads/")
		_, err := s.d.PullRequests.Branch(ctx, repo.endpoint, repo.Repository, from)
		if err == nil {
			base = from
		} else if !errors.Is(err, vcs.ErrNotFound) {
			return "", nil, err
		}
	}
	compared, err := s.d.PullRequests.Compare(ctx, repo.endpoint, repo.Repository, from, head)
	if errors.Is(err, vcs.ErrNotFound) && from != base {
		// This Source lacks the base ref, so the Session started from its
		// default branch.
		compared, err = s.d.PullRequests.Compare(ctx, repo.endpoint, repo.Repository, base, head)
	}
	if err != nil {
		return "", nil, err
	}
	if len(compared.Added) == 0 {
		return "", nil, o.NewErrInvalidInput(fmt.Sprintf("branch %s has no commits that %s lacks", run.Branch, from))
	}
	commits := make([]string, len(compared.Added))
	for i, c := range compared.Added {
		commits[i] = c.SHA
	}
	return base, commits, nil
}

func withoutRecorded(commits []string, changes []*provenance.Change) []string {
	return slices.DeleteFunc(slices.Clone(commits), func(sha string) bool {
		return slices.ContainsFunc(changes, func(c *provenance.Change) bool {
			return slices.Contains(c.CommitSHAs(), sha)
		})
	})
}

// records says whether a Change ties the Session to the pull request.
func records(c *provenance.Change, run *o.Session, url string) bool {
	return c.SessionID() != nil && *c.SessionID() == run.ID && c.ExternalRef() != nil && *c.ExternalRef() == url
}

// recordPullRequest records the commits that no Change holds yet. CI may have
// recorded them all when they were pushed, and then there is no new Change.
func (s *Service) recordPullRequest(ctx context.Context, who identity.Caller, run *o.Session, title string, pr *sessionapi.PullRequest) error {
	return s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if len(pr.Commits) > 0 {
			change, err := s.d.Changes.RecordChange(ctx, who.Actor, provenance.RecordChangeInput{
				OrganizationID: run.OrganizationID,
				SourceID:       pr.SourceID,
				SessionID:      &run.ID,
				WorkItemID:     &run.WorkItemID,
				Title:          title,
				ExternalRef:    optional.Of(pr.URL),
				CommitSHAs:     pr.Commits,
			})
			if err != nil {
				return err
			}
			pr.ChangeID = change.ID()
		}
		// The Work Item is locked before the Session, as when one starts.
		item, err := s.d.Items.GetWorkItemForUpdate(ctx, run.OrganizationID, run.WorkItemID)
		if err != nil {
			return err
		}
		if item.Status() == workitem.StatusInProgress && !item.Archived() {
			if err := s.moveWorkItem(ctx, item, workitem.StatusInReview); err != nil {
				return err
			}
		}
		if err := s.recordTool(ctx, who, run.ID, "pull_request", "session.pull_request_opened", pr); err != nil {
			return err
		}
		opened := vcs.PullRequest{Number: pr.Number, URL: pr.URL, Base: pr.Base}
		return s.d.Store.InsertPullRequest(ctx, o.NewPullRequest(run, pr.SourceID, opened))
	})
}

// ErrCannotWait is for the model to read.
var ErrCannotWait = errors.New("this Session's worker is too old to wait for an answer: go on with your best judgement, and say what you assumed")

const afterAsking = "The person can see your question and its choices. End your turn now: call no other tool, and say only that you are waiting for the answer, which arrives as your next message."

// AskQuestion makes the Session wait for a person's answer.
func (s *Service) AskQuestion(ctx context.Context, who identity.Caller, id string, in sessionapi.QuestionInput) (*sessionapi.QuestionAsked, error) {
	run, err := s.calling(ctx, who, id, sessionapi.ToolAskQuestion)
	if err != nil {
		return nil, err
	}
	// A worker that takes no answers would finish the Session at the end of
	// this turn.
	reports, err := s.d.Inbox.WorkerReports(ctx, run.OrganizationID, []string{run.WorkerPrincipalID})
	if err != nil {
		return nil, err
	}
	if len(reports) != 1 || !reports[0].TakesAnswers {
		return nil, ErrCannotWait
	}
	if ctx, err = s.allow(ctx, who, run.ProjectID, o.PermissionSessionCreate, "session.ask_question"); err != nil {
		return nil, err
	}
	var asked o.Question
	err = s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		run, err := s.d.Store.Session(ctx, who.OrganizationID, id, true)
		if err != nil {
			return err
		}
		// The harness can be ahead of its worker's report that it started, or
		// that it has the last answer.
		started := run.Status == o.Provisioning
		answered := run.Status == o.Waiting && !run.AwaitsAnswer()
		if started || answered {
			if err := s.resume(ctx, who, run); err != nil {
				return err
			}
		}
		before := *run
		if err := run.Ask(in.Question, in.Choices); err != nil {
			return err
		}
		asked = *run.Question
		if err := s.d.Store.UpdateStatus(ctx, run); err != nil {
			return err
		}
		if err := s.recordTool(ctx, who, id, "question", "session.question_asked", asked); err != nil {
			return err
		}
		return s.recordStatus(ctx, who, run, &before)
	})
	if err != nil {
		return nil, err
	}
	return &sessionapi.QuestionAsked{QuestionID: asked.ID, AnswerBy: asked.AnswerBy, Next: afterAsking}, nil
}

package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/events"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func (s *Service) recordStatus(ctx context.Context, who identity.Caller, run *o.Session, before *o.Session) error {
	status := o.SessionStatusChanged{SessionID: run.ID, WorkItemID: run.WorkItemID, Status: run.Status, Reason: run.StatusReason}
	body, err := json.Marshal(status)
	if err != nil {
		return err
	}
	if err := s.d.Store.AppendEvent(ctx, run, "status_changed", body, clock.Now()); err != nil {
		return err
	}
	if before != nil && s.d.Watcher != nil {
		if err := s.d.Watcher.SessionChanged(ctx, run); err != nil {
			return err
		}
	}
	envelopes, err := events.Wrap(ctx, events.Source{OrganizationID: run.OrganizationID, AggregateType: "orchestration.Session", AggregateID: run.ID}, status)
	if err != nil {
		return err
	}
	if err := s.d.Writer.Outbox.Record(ctx, envelopes...); err != nil {
		return err
	}
	e := audit.Event{Type: "session.created", Actor: who.Actor, OrganizationID: run.OrganizationID, ResourceID: run.ID, After: run}
	if before != nil {
		e.Type = "session." + string(run.Status)
		e.Before = before
	}
	if who.Actor.IsSystem() {
		return s.d.Writer.Audit.Record(ctx, e)
	}
	return s.d.Writer.AuditRecord(ctx, e)
}

func (s *Service) control(ctx context.Context, who identity.Caller, id, action string, apply func(context.Context, *o.Session) error) (*o.Session, error) {
	var run *o.Session
	err := s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		var err error
		run, err = s.d.Store.Session(ctx, who.OrganizationID, id, true)
		if err != nil {
			return err
		}
		authorized, err := s.allow(ctx, who, run.ProjectID, o.PermissionSessionManage, action)
		if errors.Is(err, authorization.ErrDenied) && who.Actor.PrincipalID == run.DelegatorPrincipalID {
			authorized, err = s.allow(ctx, who, run.ProjectID, o.PermissionSessionCreate, action)
		}
		if err != nil {
			return err
		}
		// Managers can stop a personal Session, but only its owner can
		// authorize more work against their subscription.
		if run.AgentConfig.ClaudeSubscription && action != "session.cancel" &&
			(!who.Actor.IsUser() || who.Actor.PrincipalID != run.DelegatorPrincipalID) {
			return authorization.ErrDenied
		}
		return apply(authorized, run)
	})
	if err != nil {
		return nil, err
	}
	return run, nil
}

func (s *Service) Cancel(ctx context.Context, who identity.Caller, id string) (*o.Session, error) {
	return s.control(ctx, who, id, "session.cancel", func(ctx context.Context, run *o.Session) error {
		if run.Status == o.Cancelled {
			return nil
		}
		if run.Status.Terminal() {
			return o.ErrConflict
		}
		if run.WorkerPrincipalID != "" {
			// A downgrade must never prevent revocation.
			if err := s.sendControl(ctx, run, "stop", w.Control{}); err != nil && !errors.Is(err, runner.ErrUnsupportedContract) {
				return err
			}
		}
		return s.end(ctx, who, run, o.Cancelled, "", "")
	})
}

func (s *Service) Steer(ctx context.Context, who identity.Caller, id, message string) (*o.Session, error) {
	return s.SteerFrom(ctx, who, id, message, "")
}

// SteerFrom is Steer for a message that the person wrote in the comment at
// commentURL.
func (s *Service) SteerFrom(ctx context.Context, who identity.Caller, id, message, commentURL string) (*o.Session, error) {
	if strings.TrimSpace(message) == "" {
		return nil, o.NewErrInvalidInput("a message is required")
	}
	return s.control(ctx, who, id, "session.steer", func(ctx context.Context, run *o.Session) error {
		if run.Status.Terminal() {
			return o.ErrConflict
		}
		// Whatever a person says to a waiting Session is its answer. Said about a
		// plan, it asks for changes: only ApprovePlan approves one.
		kind, audited := "steer", "session.steered"
		control := w.Control{Message: message}
		event := map[string]string{"message": message, "principal_id": who.Actor.PrincipalID}
		if commentURL != "" {
			event["comment_url"] = commentURL
		}
		if run.AwaitsAnswer() {
			if who.Actor.IsAgent() {
				return authorization.ErrDenied
			}
			if err := run.Answer(); err != nil {
				return err
			}
			if err := s.d.Store.UpdateStatus(ctx, run); err != nil {
				return err
			}
			kind, audited = "answer", "session.question_answered"
			control.QuestionID = run.Question.ID
			if run.Question.Kind == o.KindPlan {
				audited = "session.plan_changes_requested"
				control.Decision = w.PlanChangesRequested
			}
			event["question_id"] = run.Question.ID
		}
		body, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if err := s.d.Store.AppendEvent(ctx, run, "steer", body, clock.Now()); err != nil {
			return err
		}
		if run.WorkerPrincipalID != "" {
			if err := s.sendControl(ctx, run, kind, control); err != nil {
				return err
			}
		}
		record := audit.Event{Type: audited, Actor: who.Actor, OrganizationID: run.OrganizationID, ResourceID: run.ID}
		if commentURL != "" {
			record.After = map[string]string{"comment_url": commentURL}
		}
		return s.d.Writer.AuditRecord(ctx, record)
	})
}

func (s *Service) sendControl(ctx context.Context, run *o.Session, kind string, control w.Control) error {
	control.SessionID = run.ID
	version := int32(1)
	if control.Decision != "" {
		version = 2
	}
	body, err := json.Marshal(control)
	if err != nil {
		return err
	}
	if len(body) > runner.MaxBodyBytes {
		return o.ErrInvalid
	}
	_, err = s.d.Inbox.Append(ctx, runner.Recipient{OrganizationID: run.OrganizationID, PrincipalID: run.WorkerPrincipalID}, runner.MessageInput{Type: kind, ContractVersion: version, Body: body, ExpiresAt: clock.Now().Add(w.WaitingTimeout)})
	return err
}

func (s *Service) end(ctx context.Context, who identity.Caller, run *o.Session, status o.SessionStatus, reason, summary string) error {
	before := *run
	if err := run.Transition(status, reason); err != nil {
		return err
	}
	run.Summary = summary
	if err := s.d.Store.UpdateStatus(ctx, run); err != nil {
		return err
	}
	if err := s.d.Identities.Revoke(ctx, who.Actor, run.OrganizationID, run.PrincipalID); err != nil {
		return err
	}
	return s.recordStatus(ctx, who, run, &before)
}

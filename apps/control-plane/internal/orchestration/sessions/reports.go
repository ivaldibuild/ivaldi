package sessions

import (
	"context"
	"encoding/json"

	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func statusOf(run *o.Session) w.WorkerStatus {
	status := w.WorkerStatus{ID: run.ID, Status: string(run.Status)}
	if run.Status == o.Waiting && run.Question != nil {
		status.Question = &w.OpenQuestion{ID: run.Question.ID, Plan: run.Question.Kind == o.KindPlan, AnswerBy: run.Question.AnswerBy}
	}
	return status
}

func (s *Service) owned(ctx context.Context, who identity.Caller, id string, lock bool) (*o.Session, error) {
	worker, err := s.worker(ctx, who)
	if err != nil {
		return nil, err
	}
	run, err := s.d.Store.Session(ctx, who.OrganizationID, id, lock)
	if err != nil {
		return nil, err
	}
	if worker.Pool() != run.WorkerPoolID || worker.ID() != run.WorkerPrincipalID {
		return nil, authorization.ErrDenied
	}
	if !run.Status.Terminal() && (run.LeaseExpiresAt == nil || !run.LeaseExpiresAt.After(clock.Now())) {
		return nil, o.ErrConflict
	}
	return run, nil
}

func (s *Service) report(ctx context.Context, who identity.Caller, id string, apply func(context.Context, *o.Session) error) (*w.WorkerStatus, error) {
	var result w.WorkerStatus
	err := s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		run, err := s.owned(ctx, who, id, true)
		if err != nil {
			return err
		}
		if err := apply(workerDecision(ctx), run); err != nil {
			return err
		}
		result = statusOf(run)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *Service) Finish(ctx context.Context, who identity.Caller, id string, in w.FinishSession) (*w.WorkerStatus, error) {
	status := o.SessionStatus(in.Status)
	if status != o.Succeeded && status != o.Failed || status == o.Succeeded && in.Reason != "" || in.Reason == "runner_lost" || in.Reason == o.InvalidSpec || len(in.Reason) > 512 || len(in.Summary) > w.MaxSummaryBytes {
		return nil, o.ErrInvalid
	}
	return s.report(ctx, who, id, func(ctx context.Context, run *o.Session) error {
		if run.Status == status && run.StatusReason == in.Reason && run.Summary == in.Summary {
			return nil
		}
		return s.end(ctx, who, run, status, in.Reason, in.Summary)
	})
}

// The worker cursor counts only committed worker inputs. The public log
// cursor also counts control-plane events interleaved with those inputs.
func (s *Service) Upload(ctx context.Context, who identity.Caller, id string, in w.EventBatch) (*w.WorkerStatus, error) {
	if len(in.Events) == 0 || len(in.Events) > w.MaxBatch {
		return nil, o.ErrInvalid
	}
	return s.report(ctx, who, id, func(ctx context.Context, run *o.Session) error {
		stopped := in.Stopped && run.Status == o.Cancelled
		if run.Status.Terminal() && !stopped {
			return o.ErrConflict
		}
		for _, event := range in.Events {
			if event.Sequence < 1 {
				return o.ErrInvalid
			}
			if event.Sequence <= run.LastWorkerSequence {
				continue
			}
			if event.Sequence != run.LastWorkerSequence+1 {
				return o.NewErrInvalidInput("missing worker event sequence")
			}
			if stopped && event.Kind == "status_changed" {
				run.LastWorkerSequence = event.Sequence // the Session stays cancelled
				continue
			}
			if err := s.applyEvent(ctx, who, run, event); err != nil {
				return err
			}
			run.LastWorkerSequence = event.Sequence
		}
		if !stopped {
			s.extend(run)
		}
		return s.d.Store.UpdateStatus(ctx, run)
	})
}

// resume moves a prepared or waiting Session to running. The caller saves it.
func (s *Service) resume(ctx context.Context, who identity.Caller, run *o.Session) error {
	before := *run
	if err := run.Transition(o.Running, ""); err != nil {
		return err
	}
	return s.recordStatus(ctx, who, run, &before)
}

func (s *Service) applyEvent(ctx context.Context, who identity.Caller, run *o.Session, e w.WorkerEvent) error {
	if len(e.Body) == 0 || len(e.Body) > 64*1024 || e.Body[0] != '{' || e.OccurredAt.IsZero() {
		return o.ErrInvalid
	}
	switch e.Kind {
	case "status_changed":
		var change struct {
			Status o.SessionStatus `json:"status"`
			// QuestionID says that the harness has its answer.
			QuestionID string `json:"question_id"`
		}
		// Only a question or a plan makes a Session wait.
		if json.Unmarshal(e.Body, &change) != nil || change.Status != o.Running {
			return o.ErrInvalid
		}
		if !run.ResumedBy(change.QuestionID) {
			return nil // it runs already, or has asked another question since
		}
		return s.resume(ctx, who, run)
	case "plan_proposed":
		var proposed struct {
			Plan string `json:"plan"`
		}
		if json.Unmarshal(e.Body, &proposed) != nil {
			return o.ErrInvalid
		}
		return s.proposePlan(ctx, who, run, proposed.Plan)
	case "message", "tool_call", "tool_result", "commit", "usage", "error", "setup":
		return s.d.Store.AppendEvent(ctx, run, e.Kind, e.Body, e.OccurredAt)
	default:
		return o.ErrInvalid
	}
}

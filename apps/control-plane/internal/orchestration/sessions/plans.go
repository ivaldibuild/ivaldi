package sessions

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

var (
	// ErrCannotPlan means that no worker of the pool can wait for a decision
	// on a plan.
	ErrCannotPlan = errors.New("the workers in this Worker Pool are too old to wait for a plan to be approved: update them, or start the Session without a plan")
	// ErrPlanNotApproved is for the model to read.
	ErrPlanNotApproved = errors.New("nobody has approved your plan yet: change nothing, and end your turn with the plan as your final message")
)

// proposePlan makes the Session wait for a person's decision on the plan that
// its worker reports. The caller saves it.
func (s *Service) proposePlan(ctx context.Context, who identity.Caller, run *o.Session, plan string) error {
	if run.PlanApprovedAt != nil {
		return nil // the approval is still on its way to the worker
	}
	before := *run
	if err := run.ProposePlan(plan); err != nil {
		return err
	}
	body, err := json.Marshal(run.Question)
	if err != nil {
		return err
	}
	if err := s.d.Store.AppendEvent(ctx, run, "plan_proposed", body, clock.Now()); err != nil {
		return err
	}
	if before.Status == run.Status {
		return nil
	}
	return s.recordStatus(ctx, who, run, &before)
}

// ApprovePlan lets the Session carry out the plan with this ID. The Session
// waits on until its worker has told the harness.
func (s *Service) ApprovePlan(ctx context.Context, who identity.Caller, id, planID string) (*o.Session, error) {
	return s.control(ctx, who, id, "session.approve_plan", func(ctx context.Context, run *o.Session) error {
		if who.Actor.IsAgent() {
			return authorization.ErrDenied
		}
		if err := run.ApprovePlan(planID); err != nil {
			return err
		}
		if err := s.d.Store.UpdateStatus(ctx, run); err != nil {
			return err
		}
		body, err := json.Marshal(map[string]string{"question_id": planID, "principal_id": who.Actor.PrincipalID})
		if err != nil {
			return err
		}
		if err := s.d.Store.AppendEvent(ctx, run, "plan_approved", body, clock.Now()); err != nil {
			return err
		}
		if err := s.sendControl(ctx, run, "answer", w.Control{QuestionID: planID, Decision: w.PlanApproved}); err != nil {
			return err
		}
		return s.d.Writer.AuditRecord(ctx, audit.Event{Type: "session.plan_approved", Actor: who.Actor, OrganizationID: run.OrganizationID, ResourceID: run.ID, After: run.Question})
	})
}

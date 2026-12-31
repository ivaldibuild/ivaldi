// Package fleet joins a Worker Pool's enrolled workers, which IAM keeps, with
// what each last reported.
package fleet

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
)

// missedHeartbeats is how many a worker may miss and still count as online.
const missedHeartbeats = 3

type Workloads interface {
	ListWorkerIDs(ctx context.Context, organizationID, poolID string) ([]string, error)
}

type Reports interface {
	WorkerReports(ctx context.Context, organizationID string, workers []string) ([]runner.WorkerReport, error)
	WorkerModels(ctx context.Context, organizationID string, workers []string) ([][]runner.CredentialModels, error)
}

type reader struct {
	workloads  Workloads
	principals iam.PrincipalReader
	reports    Reports
	interval   time.Duration
}

// NewReader returns a WorkerReader. interval is how often workers report.
func NewReader(workloads Workloads, principals iam.PrincipalReader, reports Reports, interval time.Duration) (runner.WorkerReader, error) {
	if workloads == nil || principals == nil || reports == nil || interval <= 0 {
		return nil, errors.New("fleet: workloads, principals, reports and a heartbeat interval are required")
	}
	return &reader{workloads, principals, reports, interval}, nil
}

// OnlineSince is the earliest last heartbeat of a worker that counts as online.
func OnlineSince(interval time.Duration) time.Time {
	return clock.Now().Add(-missedHeartbeats * interval)
}

func (r *reader) PoolModels(ctx context.Context, organizationID, poolID string) ([]runner.CredentialModels, error) {
	workers, err := r.PoolWorkers(ctx, organizationID, poolID)
	if err != nil {
		return nil, err
	}
	var online []string
	for _, w := range workers {
		if w.Online {
			online = append(online, w.ID)
		}
	}
	reports, err := r.reports.WorkerModels(ctx, organizationID, online)
	if err != nil {
		return nil, err
	}
	return runner.MergeModels(reports), nil
}

func (r *reader) PoolWorkers(ctx context.Context, organizationID, poolID string) ([]runner.Worker, error) {
	ids, err := r.workloads.ListWorkerIDs(ctx, organizationID, poolID)
	if err != nil {
		return nil, err
	}
	principals, err := r.principals.ListByIDs(ctx, organizationID, ids)
	if err != nil {
		return nil, err
	}
	reports, err := r.reports.WorkerReports(ctx, organizationID, ids)
	if err != nil {
		return nil, err
	}
	reported := make(map[string]runner.WorkerReport, len(reports))
	for _, report := range reports {
		reported[report.PrincipalID] = report
	}
	since := OnlineSince(r.interval)
	workers := make([]runner.Worker, 0, len(principals))
	for _, p := range principals {
		if p.Status != iam.PrincipalActive {
			continue
		}
		w := runner.Worker{
			ID:          p.ID,
			DisplayName: p.DisplayName,
			EnrolledAt:  p.CreatedAt,
			Outbound:    runner.OutboundUnknown,
		}
		if report, ok := reported[p.ID]; ok {
			w.LastReportAt = &report.HeartbeatAt
			w.Online = !report.HeartbeatAt.Before(since)
			w.Version = report.Version
			w.RunsSessions = report.RunsSessions
			w.FreeSlots = report.FreeSlots
			w.Outbound = report.Outbound
			w.ModelCredentials = report.ModelCredentials
			w.ModelRoutes = report.ModelRoutes
			w.TakesPlans = report.TakesPlans
			w.PoolKeys = report.PoolKeys
		}
		workers = append(workers, w)
	}
	slices.SortStableFunc(workers, func(a, b runner.Worker) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		return cmp.Or(b.EnrolledAt.Compare(a.EnrolledAt), cmp.Compare(a.ID, b.ID))
	})
	return workers, nil
}

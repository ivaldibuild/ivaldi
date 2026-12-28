// Package controlplane is the worker's client for enrolment and the runner
// channel (ADR 0020). Session requests have their own client in the worker
// package.
package controlplane

import (
	"context"
	"time"

	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Client calls the control plane. Every method makes one attempt and returns
// a *StatusError for a response other than success.
type Client interface {
	// Redeem exchanges a one-time enrolment token for a credential. It is the
	// only call that needs no credential.
	Redeem(ctx context.Context, token string) (w.EnrolledWorker, error)
	// Renew replaces the credential the client authenticates with.
	Renew(ctx context.Context) (w.WorkerCredential, error)
	// PoolKeys returns where the worker's pool keeps its keys, with access to
	// their Secret Stores.
	PoolKeys(ctx context.Context) (w.PoolKeys, error)
	Heartbeat(ctx context.Context, h w.Heartbeat) (w.RunnerIntervals, error)
	// ReportModels replaces the models that the worker's keys can use.
	ReportModels(ctx context.Context, report w.ModelsReport) error
	// Poll acknowledges messages up to after and waits up to wait for more.
	Poll(ctx context.Context, after int64, wait time.Duration) ([]w.Message, error)
}

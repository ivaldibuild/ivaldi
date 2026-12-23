package worker

import (
	"context"
	"net/http"

	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Handler acts on one type of inbox message.
//
// Handle runs on the polling loop, so it must hand long work to another
// goroutine and return. Delivery is at least once: applying a message twice,
// recognized by its ID, must be safe. A message is acknowledged once Handle
// returns, even with an error, so one bad message cannot block those behind
// it; a handler retries what is worth retrying itself.
type Handler interface {
	Type() string
	// Versions lists the contract versions of Type that Handle accepts.
	Versions() []int32
	Handle(ctx context.Context, m w.Message) error
}

// Worker is the process that keeps this machine enrolled in a Worker Pool and
// receives its work.
type Worker interface {
	// Run works until ctx ends. Without a credential it waits, not ready, for
	// a new enrolment token rather than returning.
	Run(ctx context.Context) error
	// HealthHandler serves /healthz and /readyz.
	HealthHandler() http.Handler
}

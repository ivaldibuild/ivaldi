// Package credential holds the worker's credential for the control plane: it
// redeems the enrolment token, authenticates every request, renews the
// credential at half its life, and notices when the control plane stops
// accepting it (docs/design/workload-enrolment.md).
package credential

import (
	"context"
	"errors"
	"net/http"
)

var (
	// ErrNotEnrolled means the worker holds no credential and has no
	// enrolment token it has not already tried.
	ErrNotEnrolled = errors.New("the worker is not enrolled; it needs a new enrolment token")
	// ErrCredentialLost means the control plane no longer accepts the
	// credential. The worker has forgotten it and needs a new token.
	ErrCredentialLost = errors.New("the control plane no longer accepts the worker's credential; it needs a new enrolment token")
)

// Credentials is the worker's credential for the control plane.
type Credentials interface {
	// Enrol makes sure the worker holds a credential. It redeems the
	// configured enrolment token unless that token was already tried, and
	// otherwise uses the stored credential. It returns ErrNotEnrolled when
	// neither gives one. Transient failures are retried until ctx ends.
	Enrol(ctx context.Context) error
	// Client authenticates every request with the credential.
	Client() *http.Client
	// Maintain renews the credential at half its life, ±5%, until ctx ends.
	// It returns ErrCredentialLost, after forgetting the credential, when the
	// control plane refuses it or Invalidate is called.
	Maintain(ctx context.Context) error
	// Invalidate tells Maintain that a response said the credential no longer
	// identifies an active worker.
	Invalidate(reason string)
}

// Store keeps the State between restarts.
type Store interface {
	// Load returns the stored State, empty when nothing is stored yet.
	Load() (State, error)
	Save(s State) error
}

// EnrolmentTokens reads the one-time enrolment token, or "" when none is
// configured.
type EnrolmentTokens interface {
	Token() (string, error)
}

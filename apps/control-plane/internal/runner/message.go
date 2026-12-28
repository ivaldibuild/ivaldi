package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

var (
	ErrUnsupportedContract = errors.New("worker has not advertised this message contract")
	ErrInvalidCursor       = errors.New("after must be between zero and the worker's last issued sequence")
)

const MaxBodyBytes = 64 * 1024

// Recipient identifies one enrolled worker within its Organization.
type Recipient struct {
	OrganizationID string
	PrincipalID    string
}

// Heartbeat is what a worker reports; the worker shares its definition.
type Heartbeat = workerapi.Heartbeat

type MessageInput struct {
	Type            string
	ContractVersion int32
	Body            json.RawMessage
	ExpiresAt       time.Time
}

// Message is one inbox message; the worker shares its definition.
type Message = workerapi.Message

func NewMessage(in MessageInput) (Message, error) {
	expires := in.ExpiresAt.UTC().Truncate(time.Microsecond)
	switch {
	case strings.TrimSpace(in.Type) == "" || in.ContractVersion < 1:
		return Message{}, errors.New("runner message requires a type and positive contract version")
	case len(in.Body) > MaxBodyBytes:
		return Message{}, fmt.Errorf("runner message exceeds %d bytes", MaxBodyBytes)
	case !json.Valid(in.Body):
		return Message{}, errors.New("runner message requires a JSON body")
	case !expires.After(clock.Now()):
		return Message{}, errors.New("runner message expiry must be in the future")
	}
	return Message{
		ID: id.ULID(), Type: in.Type, ContractVersion: in.ContractVersion,
		Body: in.Body, ExpiresAt: expires,
	}, nil
}

// MessageWriter appends work inside the transaction that caused it.
// The caller must propagate any error to roll back that transaction.
type MessageWriter interface {
	Append(ctx context.Context, to Recipient, in MessageInput) (Message, error)
}

type InboxStore interface {
	// WorkerReports returns what each of the workers last reported. Workers
	// that never reported are left out.
	WorkerReports(ctx context.Context, org string, workers []string) ([]WorkerReport, error)
	AvailableWorkers(ctx context.Context, org string, workers []string, since time.Time) ([]string, error)
	MessageWriter
	RecordHeartbeat(ctx context.Context, to Recipient, heartbeat Heartbeat) error
	// RecordModels replaces the models that a worker reported. It does nothing
	// for one that has sent no heartbeat.
	RecordModels(ctx context.Context, to Recipient, credentials []CredentialModels) error
	// WorkerModels returns what each of the workers last reported, in the order
	// of their IDs.
	WorkerModels(ctx context.Context, org string, workers []string) ([][]CredentialModels, error)
	Read(ctx context.Context, to Recipient, after int64) ([]Message, error)
	DeleteExpired(ctx context.Context) error
}

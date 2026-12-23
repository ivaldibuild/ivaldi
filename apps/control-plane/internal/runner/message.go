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

// Heartbeat replaces the entire set of supported versions for each message type.
type Heartbeat struct {
	ActiveSessionIDs *[]string          `json:"active_session_ids,omitempty" doc:"Renew only these held Sessions. Send an empty list after restart. Omission renews all held leases."`
	FreeSlots        *int32             `json:"free_slots,omitempty" minimum:"0" doc:"Available Session slots. Zero means busy."`
	WorkerVersion    string             `json:"worker_version" minLength:"1" maxLength:"255"`
	Contracts        map[string][]int32 `json:"contracts" doc:"Supported positive contract versions keyed by message type"`
}

type MessageInput struct {
	Type            string
	ContractVersion int32
	Body            json.RawMessage
	ExpiresAt       time.Time
}

// Message.ID is stable across retries and upgrades. Sequence is the cursor
// for this delivery and may advance when support for a held message returns.
type Message struct {
	ID              string          `json:"id"`
	Sequence        int64           `json:"sequence"`
	Type            string          `json:"type"`
	ContractVersion int32           `json:"contract_version"`
	Body            json.RawMessage `json:"body"`
	ExpiresAt       time.Time       `json:"expires_at"`
}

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
	AvailableWorkers(ctx context.Context, org string, workers []string, since time.Time) ([]string, error)
	MessageWriter
	RecordHeartbeat(ctx context.Context, to Recipient, heartbeat Heartbeat) error
	Read(ctx context.Context, to Recipient, after int64) ([]Message, error)
	DeleteExpired(ctx context.Context) error
}

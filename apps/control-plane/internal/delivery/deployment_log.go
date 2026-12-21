package delivery

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// The limits on a Deployment's log a runtime agent sends.
const (
	// MaxDeploymentLogBatch is the most lines one call may append.
	MaxDeploymentLogBatch = 500
	// MaxDeploymentLogMessage is the longest message a line may carry, in
	// characters; the runtime agent cuts longer ones.
	MaxDeploymentLogMessage = 8192
	// MaxDeploymentLogAttributes is the most bytes a line's attributes may
	// take as JSON.
	MaxDeploymentLogAttributes = 16384
	// MaxDeploymentLogAttempt is the longest attempt ID.
	MaxDeploymentLogAttempt = 64
	// DefaultDeploymentLogPage and MaxDeploymentLogPage bound a read.
	DefaultDeploymentLogPage = 500
	MaxDeploymentLogPage     = 1000
)

// DeploymentLogLevel is how severe a log line is.
type DeploymentLogLevel string

const (
	DeploymentLogDebug DeploymentLogLevel = "debug"
	DeploymentLogInfo  DeploymentLogLevel = "info"
	DeploymentLogWarn  DeploymentLogLevel = "warn"
	DeploymentLogError DeploymentLogLevel = "error"
)

// Valid reports whether l is a known level.
func (l DeploymentLogLevel) Valid() bool {
	switch l {
	case DeploymentLogDebug, DeploymentLogInfo, DeploymentLogWarn, DeploymentLogError:
		return true
	}
	return false
}

// DeploymentLogLine is one line the runtime agent logged while applying a
// Deployment. Lines are a record of what happened, like a report's detail,
// not domain state: they raise no event and no audit record. An attempt is
// one run of an apply by one runtime agent process; Sequence numbers its lines
// from zero, so a batch sent again is stored once.
type DeploymentLogLine struct {
	// Position orders every line of a Deployment; set when stored.
	Position     int64              `json:"position"`
	DeploymentID string             `json:"deployment_id"`
	Attempt      string             `json:"attempt"`
	Sequence     int                `json:"sequence"`
	Level        DeploymentLogLevel `json:"level" enum:"debug,info,warn,error"`
	Message      string             `json:"message"`
	Attributes   json.RawMessage    `json:"attributes,omitempty" required:"false"`
	LoggedAt     time.Time          `json:"logged_at"`
}

// DeploymentLogEntry is one line as a runtime agent sends it.
type DeploymentLogEntry struct {
	Sequence   int
	Level      DeploymentLogLevel
	Message    string
	Attributes json.RawMessage
	LoggedAt   time.Time
}

// AppendDeploymentLogInput is one batch of a Deployment's log from the
// Cluster's runtime agent.
type AppendDeploymentLogInput struct {
	OrganizationID string
	DeploymentID   string
	Attempt        string
	Lines          []DeploymentLogEntry
}

// Validate refuses a batch the log cannot store.
func (in AppendDeploymentLogInput) Validate() error {
	if in.Attempt == "" || len(in.Attempt) > MaxDeploymentLogAttempt {
		return NewErrInvalidInput(fmt.Sprintf("attempt must be 1 to %d characters", MaxDeploymentLogAttempt))
	}
	if len(in.Lines) > MaxDeploymentLogBatch {
		return NewErrInvalidInput(fmt.Sprintf("a batch holds at most %d lines", MaxDeploymentLogBatch))
	}
	for _, l := range in.Lines {
		switch {
		case l.Sequence < 0:
			return NewErrInvalidInput("a line's sequence cannot be negative")
		case !l.Level.Valid():
			return NewErrInvalidInput(fmt.Sprintf("line %d: unknown level %q", l.Sequence, l.Level))
		case utf8.RuneCountInString(l.Message) > MaxDeploymentLogMessage:
			return NewErrInvalidInput(fmt.Sprintf("line %d: a message holds at most %d characters", l.Sequence, MaxDeploymentLogMessage))
		case len(l.Attributes) > MaxDeploymentLogAttributes:
			return NewErrInvalidInput(fmt.Sprintf("line %d: attributes take at most %d bytes", l.Sequence, MaxDeploymentLogAttributes))
		case l.LoggedAt.IsZero():
			return NewErrInvalidInput(fmt.Sprintf("line %d: logged_at is required", l.Sequence))
		}
		if len(l.Attributes) > 0 {
			var attrs map[string]any
			if err := json.Unmarshal(l.Attributes, &attrs); err != nil {
				return NewErrInvalidInput(fmt.Sprintf("line %d: attributes must be a JSON object", l.Sequence))
			}
		}
	}
	return nil
}

// DeploymentLogQuery reads a Deployment's log after a position.
type DeploymentLogQuery struct {
	OrganizationID string
	DeploymentID   string
	// After returns only lines past this position; zero reads from the start.
	After int64
	Limit int
}

// DeploymentLog is a page of a Deployment's log.
type DeploymentLog struct {
	Lines []DeploymentLogLine `json:"lines"`
	// Next is the position to read after for the following lines: the last
	// line's, or the query's own when there were none.
	Next int64 `json:"next" doc:"Pass as after to read the lines that follow"`
}

// DeploymentLogRepository stores Deployments' logs.
type DeploymentLogRepository interface {
	// AppendDeploymentLog stores the lines, skipping any already stored for
	// the same Deployment, attempt, and sequence.
	AppendDeploymentLog(ctx context.Context, organizationID, deploymentID, attempt string, lines []DeploymentLogEntry) error
	ListDeploymentLog(ctx context.Context, query DeploymentLogQuery) ([]DeploymentLogLine, error)
}

// DeploymentLogService records and reads the log a runtime agent keeps while
// it applies a Deployment.
type DeploymentLogService interface {
	// AppendDeploymentLog stores a batch from the runtime agent of the
	// Cluster the Deployment's Target is in. An observed Deployment has no
	// log.
	AppendDeploymentLog(ctx context.Context, actor identity.Actor, in AppendDeploymentLogInput) error
	// DeploymentLog reads the log, oldest first.
	DeploymentLog(ctx context.Context, actor identity.Actor, query DeploymentLogQuery) (*DeploymentLog, error)
}

package delivery

import "github.com/ivaldibuild/ivaldi/pkg/release"

// PhaseStatus is where a Release stands in one phase of its Lifecycle.
type PhaseStatus string

const (
	// PhaseComplete means the Release has succeeded in as many of the
	// phase's Environments as the phase needs.
	PhaseComplete PhaseStatus = "complete"
	// PhaseOpen means the Release may be deployed to the phase now.
	PhaseOpen PhaseStatus = "open"
	// PhaseWaiting means an earlier phase has to succeed first.
	PhaseWaiting PhaseStatus = "waiting"
)

// ReleaseProblem says what went wrong with a Release on a Target after it
// had succeeded in the Target's Environment. It never stops a promotion;
// it is there so whoever promotes knows.
type ReleaseProblem string

const (
	ReleaseDegraded   ReleaseProblem = "degraded"
	ReleaseFailed     ReleaseProblem = "failed"
	ReleaseRolledBack ReleaseProblem = "rolled_back"
)

// ReleaseProgress is where a Release is in its Channel's Lifecycle, and
// where it can go next.
type ReleaseProgress struct {
	ReleaseID   string          `json:"release_id"`
	LifecycleID string          `json:"lifecycle_id"`
	Phases      []PhaseProgress `json:"phases"`
	// NextEnvironmentIDs are the Environments to promote the Release to:
	// those of the first phase it has not completed, from the furthest one it
	// has succeeded in. For a Release that has succeeded nowhere, that is
	// the start of its Lifecycle.
	NextEnvironmentIDs []string `json:"next_environment_ids" doc:"The Environments to promote the Release to now; empty when there are none, which reason explains"`
	// Reason says why NextEnvironmentIDs is empty.
	Reason string `json:"reason" doc:"Why there is nowhere to promote the Release to now; empty when there is"`
}

// PhaseProgress is a Release's place in one phase.
type PhaseProgress struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	Optional bool        `json:"optional"`
	Status   PhaseStatus `json:"status" enum:"complete,open,waiting"`
	// Reason says what a waiting phase waits for.
	Reason       string                `json:"reason" doc:"What a waiting phase waits for; empty otherwise"`
	Environments []EnvironmentProgress `json:"environments"`
}

// EnvironmentProgress is a Release's place in one Environment.
type EnvironmentProgress struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name"`
	// Succeeded says a Deployment of the Release has been healthy here, even
	// if it is not now: what the Lifecycle's order goes by.
	Succeeded        bool `json:"succeeded" doc:"Whether the Release has ever been healthy here"`
	ExecutionEnabled bool `json:"execution_enabled"`
	// Targets are the active ones the Application is placed on.
	Targets []TargetProgress `json:"targets"`
	// PromotableTargetIDs are the Targets a promotion here deploys to.
	PromotableTargetIDs []string `json:"promotable_target_ids" doc:"The Targets a promotion here would deploy to: those not running the Release, when its phase is open. The deploy plan's other checks still apply"`
}

// TargetProgress is a Release on one Target.
type TargetProgress struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	// Current says the Release is what runs here now.
	Current bool `json:"current" doc:"Whether the Release is what runs here now"`
	// DeploymentID and DeploymentStatus are the Release's latest Deployment
	// here, or null when it has none.
	DeploymentID     *string                   `json:"deployment_id"`
	DeploymentStatus *release.DeploymentStatus `json:"deployment_status" enum:"pending,awaiting_approval,rejected,cancelled,applying,progressing,healthy,degraded,failed,superseded"`
	Problem          *ReleaseProblem           `json:"problem" enum:"degraded,failed,rolled_back" doc:"What went wrong here after the Release had succeeded in the Environment, or null"`
}

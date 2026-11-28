package delivery

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
	"github.com/ivaldibuild/ivaldi/pkg/release"
)

// DeploymentSource says who applied a Deployment.
type DeploymentSource string

const (
	// DeploymentExecuted is a Deployment Ivaldi applied through a Target's runtime agent.
	DeploymentExecuted DeploymentSource = "executed"
	// DeploymentObserved is a Deployment another tool applied, which the runtime agent saw.
	DeploymentObserved DeploymentSource = "observed"
)

// Finding is a rule an observed Deployment broke. Ivaldi refuses to execute
// a Deployment that breaks one, so only observed Deployments carry them.
type Finding string

const (
	// FindingOutsideLifecycle means the Target's Environment is not in the
	// Lifecycle of the Release's Channel.
	FindingOutsideLifecycle Finding = "outside_lifecycle"
	// FindingPhaseNotOpen means an earlier phase of that Lifecycle has not
	// succeeded for the Release.
	FindingPhaseNotOpen Finding = "phase_not_open"
	// FindingWouldRequireApproval and FindingWouldDeny are what policy would
	// have said had Ivaldi executed it. Nothing records them until policy
	// evaluates observed Deployments.
	FindingWouldRequireApproval Finding = "would_require_approval"
	FindingWouldDeny            Finding = "would_deny"
)

// Valid reports whether f is a finding Ivaldi records.
func (f Finding) Valid() bool {
	switch f {
	case FindingOutsideLifecycle, FindingPhaseNotOpen, FindingWouldRequireApproval, FindingWouldDeny:
		return true
	}
	return false
}

// DeploymentReason says why a Deployment was made.
type DeploymentReason string

const (
	DeploymentRollout  DeploymentReason = "rollout"
	DeploymentRollback DeploymentReason = "rollback"
	DeploymentRedeploy DeploymentReason = "redeploy"
)

// Deployment is one Release of an Application applied to one Target. It
// tracks both executed and observed Deployments; v1 creates executed ones.
type Deployment struct {
	aggregate.Root
	organizationID       string
	applicationID        string
	releaseID            string
	environmentID        string
	targetID             string
	source               DeploymentSource
	reason               DeploymentReason
	status               release.DeploymentStatus
	previousDeploymentID *string
	initiatedBy          *string
	sessionID            *string
	workItemID           *string
	externalRef          json.RawMessage
	policyDecisionID     *string
	approvalRequestID    *string
	variableSnapshotID   *string
	secretVersions       []SecretVersion
	secretPaths          map[string]string
	restoresDeploymentID *string
	secretsLatest        bool
	findings             []Finding
	requestedAt          time.Time
	startedAt            *time.Time
	finishedAt           *time.Time
	succeededAt          *time.Time
	statusChangedAt      time.Time
	createdAt            time.Time
	updatedAt            time.Time
}

// DeploymentSnapshot is a Deployment's state, for repositories, audit
// records, and events. Its JSON form is part of the Deployment events'
// contract.
type DeploymentSnapshot struct {
	ID                     string                   `json:"id"`
	OrganizationID         string                   `json:"organization_id"`
	ApplicationID          string                   `json:"application_id"`
	ReleaseID              string                   `json:"release_id"`
	EnvironmentID          string                   `json:"environment_id"`
	TargetID               string                   `json:"target_id"`
	Source                 DeploymentSource         `json:"source" enum:"executed,observed"`
	Reason                 DeploymentReason         `json:"reason" enum:"rollout,rollback,redeploy"`
	Status                 release.DeploymentStatus `json:"status" enum:"pending,awaiting_approval,rejected,cancelled,applying,progressing,healthy,degraded,failed,superseded"`
	PreviousDeploymentID   *string                  `json:"previous_deployment_id"`
	InitiatedByPrincipalID *string                  `json:"initiated_by_principal_id"`
	SessionID              *string                  `json:"session_id"`
	WorkItemID             *string                  `json:"work_item_id"`
	ExternalRef            json.RawMessage          `json:"external_ref"`
	PolicyDecisionID       *string                  `json:"policy_decision_id"`
	// ApprovalRequestID is the policy approval request the Deployment
	// waited for, if it needed one.
	ApprovalRequestID *string `json:"approval_request_id"`
	// VariableSnapshotID is the revision of the Release's variables an
	// executed Deployment was requested with.
	VariableSnapshotID *string `json:"variable_snapshot_id"`
	// SecretVersions are the secrets the runtime agent resolved, by version and
	// fingerprint: what a rollback to this Deployment replays.
	SecretVersions []SecretVersion `json:"secret_versions"`
	// SecretPaths are where the Deployment's secrets are read from, by
	// variable name, fixed when it is requested. Its secret versions show
	// what was read, so they are no part of the events' contract.
	SecretPaths map[string]string `json:"-"`
	// RestoresDeploymentID is the Deployment a rollback replays: it uses
	// that Deployment's revision of variables and, unless SecretsLatest,
	// the secret versions it resolved.
	RestoresDeploymentID *string    `json:"restores_deployment_id"`
	SecretsLatest        bool       `json:"secrets_latest"`
	Findings             []Finding  `json:"findings" enum:"outside_lifecycle,phase_not_open,would_require_approval,would_deny"`
	RequestedAt          time.Time  `json:"requested_at"`
	StartedAt            *time.Time `json:"started_at"`
	FinishedAt           *time.Time `json:"finished_at"`
	SucceededAt          *time.Time `json:"succeeded_at"`
	StatusChangedAt      time.Time  `json:"status_changed_at"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

// SecretVersion is one secret a runtime agent resolved for a Deployment: where it
// was read from, the store's version of it, and a keyed fingerprint of its
// value whose key never leaves the cluster. Never the value.
type SecretVersion struct {
	// Name is the secret variable's name.
	Name    string `json:"name"`
	StoreID string `json:"store_id"`
	// Path is the path the runtime agent read, with the bindings the Release's
	// reference holds filled in for this Deployment.
	Path  string `json:"path"`
	Field string `json:"field"`
	// Version is the store's version the runtime agent read; empty for a store
	// that has none.
	Version     string `json:"version"`
	Fingerprint string `json:"fingerprint"`
	// DeliveredAs is how the chart received it.
	DeliveredAs VariableDeliverAs `json:"delivered_as" enum:"secret,value"`
}

// NewDeploymentProps describes a Deployment. A new one leaves the
// timestamps nil; a repository loading a stored one sets them.
type NewDeploymentProps struct {
	OrganizationID string
	ApplicationID  string
	ReleaseID      string
	EnvironmentID  string
	TargetID       string
	// Source defaults to executed.
	Source DeploymentSource
	// Reason defaults to rollout.
	Reason                 DeploymentReason
	Status                 release.DeploymentStatus
	PreviousDeploymentID   *string
	InitiatedByPrincipalID *string
	SessionID              *string
	WorkItemID             *string
	ExternalRef            json.RawMessage
	PolicyDecisionID       *string
	ApprovalRequestID      *string
	VariableSnapshotID     *string
	SecretVersions         []SecretVersion
	SecretPaths            map[string]string
	RestoresDeploymentID   *string
	SecretsLatest          bool
	Findings               []Finding
	RequestedAt            *time.Time
	StartedAt              *time.Time
	FinishedAt             *time.Time
	SucceededAt            *time.Time
	StatusChangedAt        *time.Time
	CreatedAt              *time.Time
	UpdatedAt              *time.Time
}

const (
	maxDeploymentReferenceLength = 30
	maxDeploymentReportIDLength  = 255
)

// NewDeployment returns a Deployment, with a new ID unless deploymentID
// gives a stored one.
func NewDeployment(props NewDeploymentProps, deploymentID *string) (*Deployment, error) {
	if err := validateRequired("organization ID", props.OrganizationID); err != nil {
		return nil, err
	}
	for name, value := range map[string]string{
		"application ID": props.ApplicationID,
		"release ID":     props.ReleaseID,
		"environment ID": props.EnvironmentID,
		"target ID":      props.TargetID,
	} {
		if err := validateRequired(name, value); err != nil {
			return nil, err
		}
	}
	if !id.Valid(Application{}.Prefix(), props.ApplicationID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not an application ID", props.ApplicationID))
	}
	if !id.Valid(Release{}.Prefix(), props.ReleaseID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not a release ID", props.ReleaseID))
	}
	if !id.Valid(Environment{}.Prefix(), props.EnvironmentID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not an environment ID", props.EnvironmentID))
	}
	if !id.Valid(Target{}.Prefix(), props.TargetID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not a target ID", props.TargetID))
	}
	if props.Source == "" {
		props.Source = DeploymentExecuted
	}
	switch props.Source {
	case DeploymentExecuted, DeploymentObserved:
	default:
		return nil, NewErrInvalidInput(fmt.Sprintf("deployment source %q must be executed or observed", props.Source))
	}
	if props.Reason == "" {
		props.Reason = DeploymentRollout
	}
	switch props.Reason {
	case DeploymentRollout, DeploymentRollback, DeploymentRedeploy:
	default:
		return nil, NewErrInvalidInput(fmt.Sprintf("deployment reason %q must be rollout, rollback, or redeploy", props.Reason))
	}
	if props.Status == "" {
		props.Status = release.DeploymentPending
	}
	if !props.Status.Valid() {
		return nil, NewErrInvalidInput(fmt.Sprintf("deployment status %q must be pending, awaiting_approval, rejected, cancelled, applying, progressing, healthy, degraded, failed, or superseded", props.Status))
	}
	if props.PreviousDeploymentID != nil && !id.Valid(Deployment{}.Prefix(), *props.PreviousDeploymentID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not a deployment ID", *props.PreviousDeploymentID))
	}
	if err := validateDeploymentReference("session ID", props.SessionID); err != nil {
		return nil, err
	}
	if err := validateDeploymentReference("work item ID", props.WorkItemID); err != nil {
		return nil, err
	}
	if props.InitiatedByPrincipalID != nil && !id.Valid("prn", *props.InitiatedByPrincipalID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not a principal ID", *props.InitiatedByPrincipalID))
	}
	if props.VariableSnapshotID != nil && !id.Valid(ReleaseVariables{}.Prefix(), *props.VariableSnapshotID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not a release variables ID", *props.VariableSnapshotID))
	}
	if props.RestoresDeploymentID != nil && !id.Valid(Deployment{}.Prefix(), *props.RestoresDeploymentID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not a deployment ID", *props.RestoresDeploymentID))
	}
	if (props.RestoresDeploymentID != nil || props.SecretsLatest) && props.Reason != DeploymentRollback {
		return nil, NewErrInvalidInput("only a rollback restores a deployment or chooses its secrets")
	}
	if props.PolicyDecisionID != nil && !id.Valid(authorization.DecisionPrefix, *props.PolicyDecisionID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not a decision ID", *props.PolicyDecisionID))
	}
	if props.ApprovalRequestID != nil && !id.Valid(approvalRequestPrefix, *props.ApprovalRequestID) {
		return nil, NewErrInvalidInput(fmt.Sprintf("%q is not an approval request ID", *props.ApprovalRequestID))
	}
	if len(props.ExternalRef) > 0 && !json.Valid(props.ExternalRef) {
		return nil, NewErrInvalidInput("external reference must be valid JSON")
	}
	if err := validateFindings(props.Source, props.Findings); err != nil {
		return nil, err
	}

	now := clock.Now()
	findings := slices.Clone(props.Findings)
	if findings == nil {
		findings = []Finding{}
	}
	d := &Deployment{
		organizationID:       props.OrganizationID,
		applicationID:        props.ApplicationID,
		releaseID:            props.ReleaseID,
		environmentID:        props.EnvironmentID,
		targetID:             props.TargetID,
		source:               props.Source,
		reason:               props.Reason,
		status:               props.Status,
		previousDeploymentID: optional.OfPtr(props.PreviousDeploymentID),
		initiatedBy:          optional.OfPtr(props.InitiatedByPrincipalID),
		sessionID:            optional.OfPtr(props.SessionID),
		workItemID:           optional.OfPtr(props.WorkItemID),
		externalRef:          append(json.RawMessage(nil), props.ExternalRef...),
		policyDecisionID:     optional.OfPtr(props.PolicyDecisionID),
		approvalRequestID:    optional.OfPtr(props.ApprovalRequestID),
		variableSnapshotID:   optional.OfPtr(props.VariableSnapshotID),
		secretVersions:       slices.Clone(props.SecretVersions),
		secretPaths:          maps.Clone(props.SecretPaths),
		restoresDeploymentID: optional.OfPtr(props.RestoresDeploymentID),
		secretsLatest:        props.SecretsLatest,
		findings:             findings,
		requestedAt:          timeOr(props.RequestedAt, now),
		startedAt:            clock.CopyTime(props.StartedAt),
		finishedAt:           clock.CopyTime(props.FinishedAt),
		succeededAt:          clock.CopyTime(props.SucceededAt),
		statusChangedAt:      timeOr(props.StatusChangedAt, now),
		createdAt:            timeOr(props.CreatedAt, now),
		updatedAt:            timeOr(props.UpdatedAt, now),
	}
	root, err := newRoot(Deployment{}.Prefix(), deploymentID)
	if err != nil {
		return nil, err
	}
	d.Root = root
	if d.IsNew() {
		d.RecordEvent(DeploymentCreated{d.Snapshot()})
	}
	return d, nil
}

func validateDeploymentReference(name string, value *string) error {
	if value == nil || *value == "" {
		return nil
	}
	if len(*value) > maxDeploymentReferenceLength {
		return NewErrInvalidInput(fmt.Sprintf("%s must be 1-%d characters", name, maxDeploymentReferenceLength))
	}
	return nil
}

func validateFindings(source DeploymentSource, findings []Finding) error {
	if len(findings) > 0 && source != DeploymentObserved {
		return NewErrInvalidInput("only an observed deployment has findings")
	}
	seen := map[Finding]bool{}
	for _, f := range findings {
		if !f.Valid() {
			return NewErrInvalidInput(fmt.Sprintf("%q is not a deployment finding", f))
		}
		if seen[f] {
			return NewErrInvalidInput(fmt.Sprintf("finding %q is listed twice", f))
		}
		seen[f] = true
	}
	return nil
}

func (Deployment) Prefix() string                      { return "dep" }
func (d *Deployment) OrganizationID() string           { return d.organizationID }
func (d *Deployment) ApplicationID() string            { return d.applicationID }
func (d *Deployment) ReleaseID() string                { return d.releaseID }
func (d *Deployment) EnvironmentID() string            { return d.environmentID }
func (d *Deployment) TargetID() string                 { return d.targetID }
func (d *Deployment) Source() DeploymentSource         { return d.source }
func (d *Deployment) Reason() DeploymentReason         { return d.reason }
func (d *Deployment) Status() release.DeploymentStatus { return d.status }
func (d *Deployment) PreviousDeploymentID() *string    { return copyString(d.previousDeploymentID) }
func (d *Deployment) PolicyDecisionID() *string        { return copyString(d.policyDecisionID) }
func (d *Deployment) ApprovalRequestID() *string       { return copyString(d.approvalRequestID) }
func (d *Deployment) VariableSnapshotID() *string      { return copyString(d.variableSnapshotID) }

func (d *Deployment) RestoresDeploymentID() *string { return copyString(d.restoresDeploymentID) }
func (d *Deployment) SecretsLatest() bool           { return d.secretsLatest }

// SecretVersions returns the secrets the runtime agent resolved for the Deployment.
func (d *Deployment) SecretVersions() []SecretVersion {
	if d.secretVersions == nil {
		return []SecretVersion{}
	}
	return slices.Clone(d.secretVersions)
}

// SecretPaths returns where the Deployment's secrets are read from, by
// variable name, as fixed when it was requested; nil for one requested before
// they were fixed.
func (d *Deployment) SecretPaths() map[string]string { return maps.Clone(d.secretPaths) }

// ReadSecretsFrom fixes where the Deployment's secrets are read from, with
// their bindings filled in, once, when it is requested: what it reads cannot
// change if a slug a path binds is renamed before the runtime agent reports. It is
// part of the request, so it records no event of its own.
func (d *Deployment) ReadSecretsFrom(paths map[string]string) error {
	if d.secretPaths != nil {
		return NewErrInvalidInput("where a deployment's secrets are read from is fixed when it is requested")
	}
	if paths == nil {
		paths = map[string]string{}
	}
	d.secretPaths = maps.Clone(paths)
	return nil
}

// RecordSecretVersions records which version of each secret the runtime agent
// resolved, and its fingerprint, before it applied anything. It is usage
// the runtime agent reports, so it records no event of its own.
func (d *Deployment) RecordSecretVersions(versions []SecretVersion) error {
	if len(versions) > MaxVariablesPerOwner*2 {
		return NewErrInvalidInput("the report names more secrets than a deployment can use")
	}
	for _, v := range versions {
		if v.Name == "" || len(v.Version) > maxSecretFieldLength || len(v.Fingerprint) > maxSecretFieldLength {
			return NewErrInvalidInput("a reported secret needs its variable's name, and a version and fingerprint of at most 255 characters")
		}
	}
	d.secretVersions = slices.Clone(versions)
	d.updatedAt = clock.Now()
	return nil
}
func (d *Deployment) Findings() []Finding        { return slices.Clone(d.findings) }
func (d *Deployment) RequestedAt() time.Time     { return d.requestedAt }
func (d *Deployment) StartedAt() *time.Time      { return clock.CopyTime(d.startedAt) }
func (d *Deployment) FinishedAt() *time.Time     { return clock.CopyTime(d.finishedAt) }
func (d *Deployment) SucceededAt() *time.Time    { return clock.CopyTime(d.succeededAt) }
func (d *Deployment) StatusChangedAt() time.Time { return d.statusChangedAt }
func (d *Deployment) CreatedAt() time.Time       { return d.createdAt }
func (d *Deployment) UpdatedAt() time.Time       { return d.updatedAt }

func (d *Deployment) Snapshot() DeploymentSnapshot {
	return DeploymentSnapshot{
		ID: d.ID(), OrganizationID: d.organizationID, ApplicationID: d.applicationID, ReleaseID: d.releaseID,
		EnvironmentID: d.environmentID, TargetID: d.targetID, Source: d.source, Reason: d.reason,
		Status: d.status, PreviousDeploymentID: copyString(d.previousDeploymentID),
		InitiatedByPrincipalID: copyString(d.initiatedBy), SessionID: copyString(d.sessionID),
		WorkItemID: copyString(d.workItemID), ExternalRef: append(json.RawMessage(nil), d.externalRef...),
		PolicyDecisionID: copyString(d.policyDecisionID), ApprovalRequestID: copyString(d.approvalRequestID), VariableSnapshotID: copyString(d.variableSnapshotID), SecretVersions: d.SecretVersions(),
		SecretPaths:          d.SecretPaths(),
		RestoresDeploymentID: copyString(d.restoresDeploymentID), SecretsLatest: d.secretsLatest,
		Findings:    slices.Clone(d.findings),
		RequestedAt: d.requestedAt, StartedAt: clock.CopyTime(d.startedAt), FinishedAt: clock.CopyTime(d.finishedAt),
		SucceededAt: clock.CopyTime(d.succeededAt), StatusChangedAt: d.statusChangedAt,
		CreatedAt: d.createdAt, UpdatedAt: d.updatedAt,
	}
}

// MoveTo changes a Deployment's status, applying the shared transition rules
// and recording the status change. Moving to the current status does nothing.
func (d *Deployment) MoveTo(status release.DeploymentStatus) error {
	if status == d.status {
		return nil
	}
	if err := release.CheckDeploymentMove(d.status, status); err != nil {
		return fmt.Errorf("%w: %w", ErrDeploymentStatus, err)
	}
	previous := d.status
	now := clock.Now()
	d.status = status
	d.statusChangedAt = now
	d.updatedAt = now
	if status == release.DeploymentApplying && d.startedAt == nil {
		d.startedAt = &now
	}
	if d.finishedAt == nil && deploymentFinished(status) {
		d.finishedAt = &now
	}
	if status == release.DeploymentHealthy && d.succeededAt == nil {
		d.succeededAt = &now
	}
	d.RecordEvent(DeploymentStatusChanged{Deployment: d.Snapshot(), PreviousStatus: previous})
	return nil
}

// approvalRequestPrefix starts the IDs of policy's approval requests.
const approvalRequestPrefix = "apr"

// WaitFor records the approval request a new Deployment awaiting approval
// waits for. The request is opened for the Deployment's ID, so this comes
// after the Deployment is built and before it is saved, and the created
// event it already recorded is brought up to date rather than followed by
// another.
func (d *Deployment) WaitFor(approvalRequestID string) error {
	if !d.IsNew() || d.status != release.DeploymentAwaitingApproval || d.approvalRequestID != nil {
		return fmt.Errorf("%w: deployment %s is %s and cannot wait for another approval", ErrDeploymentStatus, d.ID(), d.status)
	}
	if !id.Valid(approvalRequestPrefix, approvalRequestID) {
		return NewErrInvalidInput(fmt.Sprintf("%q is not an approval request ID", approvalRequestID))
	}
	d.approvalRequestID = &approvalRequestID
	for _, e := range d.PullEvents() {
		if _, created := e.(DeploymentCreated); created {
			e = DeploymentCreated{d.Snapshot()}
		}
		d.RecordEvent(e)
	}
	return nil
}

// Approve moves a Deployment awaiting approval to applying, recording the
// decision that approved it, which names the approver.
func (d *Deployment) Approve(decisionID string) error {
	if d.status != release.DeploymentAwaitingApproval {
		return fmt.Errorf("%w: deployment %s is %s, not awaiting approval", ErrDeploymentStatus, d.ID(), d.status)
	}
	if !id.Valid(authorization.DecisionPrefix, decisionID) {
		return NewErrInvalidInput(fmt.Sprintf("%q is not a decision ID", decisionID))
	}
	d.policyDecisionID = &decisionID
	return d.MoveTo(release.DeploymentApplying)
}

func deploymentFinished(status release.DeploymentStatus) bool {
	return slices.Contains([]release.DeploymentStatus{
		release.DeploymentRejected, release.DeploymentCancelled, release.DeploymentHealthy,
		release.DeploymentDegraded, release.DeploymentFailed,
	}, status)
}

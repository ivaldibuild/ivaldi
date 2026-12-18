package delivery

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

// RuntimeAgentFailure is a refused runtime agent enrolment, kept for the operator. It names
// no credential: the reason says what to fix, and may name the Cluster whose
// runtime agent already uses the identity. Only cluster.read holders see it; the
// enrolment token's holder gets a generic refusal.
type RuntimeAgentFailure struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// Cluster is a Kubernetes cluster an Organization deploys to. One runtime
// runtime agent serves the whole Cluster, and through it every Target in it. It
// belongs to the Organization rather than a Workspace, because one cluster
// usually hosts several Workspaces' Environments.
//
// A Cluster holds no credentials: its runtime agent reaches it with its own
// in-cluster identity (ADR 0014).
type Cluster struct {
	aggregate.Root
	organizationID           string
	slug                     string
	displayName              string
	runtime                  Runtime
	runtimeAgentPrincipalID  *string
	runtimeAgentCapabilities map[string]any
	runtimeAgentLastFailure  *RuntimeAgentFailure
	lastReportedAt           *time.Time
	createdAt                time.Time
	updatedAt                time.Time
	deletedAt                *time.Time
}

// ClusterSnapshot is a Cluster's state, for repositories, audit records, and
// events. Its JSON form is part of the Cluster events' contract.
type ClusterSnapshot struct {
	ID                       string               `json:"id"`
	OrganizationID           string               `json:"organization_id"`
	Slug                     string               `json:"slug"`
	DisplayName              string               `json:"display_name"`
	Runtime                  Runtime              `json:"runtime"`
	RuntimeAgentPrincipalID  *string              `json:"runtime_agent_principal_id"`
	RuntimeAgentCapabilities map[string]any       `json:"runtime_agent_capabilities"`
	RuntimeAgentLastFailure  *RuntimeAgentFailure `json:"runtime_agent_last_failure"`
	LastReportedAt           *time.Time           `json:"last_reported_at"`
	CreatedAt                time.Time            `json:"created_at"`
	UpdatedAt                time.Time            `json:"updated_at"`
	DeletedAt                *time.Time           `json:"deleted_at"`
}

// NewClusterProps describes a Cluster. A new one leaves the timestamps nil; a
// repository loading a stored one sets them.
type NewClusterProps struct {
	OrganizationID string
	// Slug is derived from DisplayName when empty. It cannot change later.
	Slug        string
	DisplayName string
	Runtime     Runtime
	// RuntimeAgentPrincipalID is the IAM workload principal of the runtime agent,
	// if one is enrolled.
	RuntimeAgentPrincipalID *string
	// RuntimeAgentCapabilities are the cluster-wide facts the runtime agent last reported.
	RuntimeAgentCapabilities map[string]any
	// RuntimeAgentLastFailure is the last refused enrolment, if any.
	RuntimeAgentLastFailure *RuntimeAgentFailure
	LastReportedAt          *time.Time
	CreatedAt               *time.Time
	UpdatedAt               *time.Time
	DeletedAt               *time.Time
}

// UpdateClusterProps changes the fields that are set. A Cluster's slug and
// runtime do not change.
type UpdateClusterProps struct {
	DisplayName *string
}

// NewCluster returns a Cluster, with a new ID unless clusterID gives a stored
// one.
func NewCluster(props NewClusterProps, clusterID *string) (*Cluster, error) {
	if err := validateRequired("organization ID", props.OrganizationID); err != nil {
		return nil, err
	}
	root, err := newRoot(Cluster{}.Prefix(), clusterID)
	if err != nil {
		return nil, err
	}
	if err := validateDisplayName(props.DisplayName); err != nil {
		return nil, err
	}
	s, err := slugOrDerived(props.Slug, props.DisplayName)
	if err != nil {
		return nil, err
	}
	if err := validateRuntime(props.Runtime); err != nil {
		return nil, err
	}
	capabilities, err := copyCapabilities(props.RuntimeAgentCapabilities)
	if err != nil {
		return nil, err
	}
	failure, err := copyRuntimeAgentFailure(props.RuntimeAgentLastFailure)
	if err != nil {
		return nil, err
	}

	now := clock.Now()
	c := &Cluster{
		Root:                     root,
		organizationID:           props.OrganizationID,
		slug:                     s,
		displayName:              props.DisplayName,
		runtime:                  props.Runtime,
		runtimeAgentPrincipalID:  optional.OfPtr(props.RuntimeAgentPrincipalID),
		runtimeAgentCapabilities: capabilities,
		runtimeAgentLastFailure:  failure,
		lastReportedAt:           clock.CopyTime(props.LastReportedAt),
		createdAt:                timeOr(props.CreatedAt, now),
		updatedAt:                timeOr(props.UpdatedAt, now),
		deletedAt:                clock.CopyTime(props.DeletedAt),
	}
	if c.IsNew() {
		c.RecordEvent(ClusterCreated{c.Snapshot()})
	}
	return c, nil
}

// validateRuntime checks a runtime against the ones delivery serves. New
// runtimes add themselves here.
func validateRuntime(runtime Runtime) error {
	switch runtime {
	case RuntimeKubernetes:
		return nil
	default:
		return NewErrInvalidInput(fmt.Sprintf("runtime %q is not supported; use kubernetes", runtime))
	}
}

// copyCapabilities validates that capabilities are a JSON object of bounded
// size and copies them, so the aggregate cannot be changed through the map a
// caller passed in. An empty map is the runtime agent's "reported nothing yet". The
// copy goes through JSON so a stored report is exactly what a reload gives.
func copyCapabilities(capabilities map[string]any) (map[string]any, error) {
	if len(capabilities) == 0 {
		return map[string]any{}, nil
	}
	encoded, err := json.Marshal(capabilities)
	if err != nil {
		return nil, NewErrInvalidInput("runtime agent capabilities must be a JSON object")
	}
	if len(encoded) > maxClusterCapabilitiesBytes {
		return nil, NewErrInvalidInput(fmt.Sprintf("runtime agent capabilities must be at most %d bytes", maxClusterCapabilitiesBytes))
	}
	var copied map[string]any
	if err := json.Unmarshal(encoded, &copied); err != nil {
		return nil, NewErrInvalidInput("runtime agent capabilities must be a JSON object")
	}
	return copied, nil
}

// cloneCapabilities deep-copies capabilities that copyCapabilities already
// accepted, so a caller cannot change the Cluster through a nested list or
// object. After the JSON round trip, values are only objects, lists, and
// scalars.
func cloneCapabilities(capabilities map[string]any) map[string]any {
	copied := make(map[string]any, len(capabilities))
	for k, v := range capabilities {
		copied[k] = cloneJSONValue(v)
	}
	return copied
}

func cloneJSONValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return cloneCapabilities(v)
	case []any:
		copied := make([]any, len(v))
		for i, item := range v {
			copied[i] = cloneJSONValue(item)
		}
		return copied
	default:
		return v
	}
}

func copyRuntimeAgentFailure(failure *RuntimeAgentFailure) (*RuntimeAgentFailure, error) {
	if failure == nil {
		return nil, nil
	}
	if failure.Reason == "" || len(failure.Reason) > maxRuntimeAgentFailureReasonLength {
		return nil, NewErrInvalidInput(fmt.Sprintf("a runtime agent failure reason must be 1-%d characters", maxRuntimeAgentFailureReasonLength))
	}
	copied := *failure
	return &copied, nil
}

func (Cluster) Prefix() string                      { return "cls" }
func (c *Cluster) OrganizationID() string           { return c.organizationID }
func (c *Cluster) Slug() string                     { return c.slug }
func (c *Cluster) DisplayName() string              { return c.displayName }
func (c *Cluster) Runtime() Runtime                 { return c.runtime }
func (c *Cluster) RuntimeAgentPrincipalID() *string { return copyString(c.runtimeAgentPrincipalID) }
func (c *Cluster) RuntimeAgentCapabilities() map[string]any {
	return cloneCapabilities(c.runtimeAgentCapabilities)
}
func (c *Cluster) LastReportedAt() *time.Time { return clock.CopyTime(c.lastReportedAt) }
func (c *Cluster) CreatedAt() time.Time       { return c.createdAt }
func (c *Cluster) UpdatedAt() time.Time       { return c.updatedAt }
func (c *Cluster) DeletedAt() *time.Time      { return clock.CopyTime(c.deletedAt) }

func (c *Cluster) RuntimeAgentLastFailure() *RuntimeAgentFailure {
	if c.runtimeAgentLastFailure == nil {
		return nil
	}
	copied := *c.runtimeAgentLastFailure
	return &copied
}

func (c *Cluster) Archived() bool { return c.deletedAt != nil }

// SecretSupport returns what the Cluster's runtime agent last said it can
// read secrets with: nothing until it has reported.
func (c *Cluster) SecretSupport() AgentSecrets {
	return AgentSecrets{
		Kinds:       capabilityStrings(c.runtimeAgentCapabilities["secret_store_kinds"]),
		Modes:       capabilityStrings(c.runtimeAgentCapabilities["secret_store_modes"]),
		Credentials: capabilityStrings(c.runtimeAgentCapabilities["secret_store_credentials"]),
	}
}

// ChartSources returns where the Cluster's runtime agent last said it can
// fetch charts from, as Registry kinds. A runtime agent that reports none
// fetches from OCI registries only.
func (c *Cluster) ChartSources() []string {
	if sources := capabilityStrings(c.runtimeAgentCapabilities["chart_sources"]); len(sources) > 0 {
		return sources
	}
	return []string{string(RegistryOCI)}
}

// capabilityStrings reads a list of strings from a runtime agent's
// capabilities, which hold []any once read back from the database.
func capabilityStrings(value any) []string {
	var out []string
	switch values := value.(type) {
	case []string:
		out = slices.Clone(values)
	case []any:
		for _, v := range values {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func (c *Cluster) Snapshot() ClusterSnapshot {
	return ClusterSnapshot{
		ID:                       c.ID(),
		OrganizationID:           c.organizationID,
		Slug:                     c.slug,
		DisplayName:              c.displayName,
		Runtime:                  c.runtime,
		RuntimeAgentPrincipalID:  copyString(c.runtimeAgentPrincipalID),
		RuntimeAgentCapabilities: cloneCapabilities(c.runtimeAgentCapabilities),
		RuntimeAgentLastFailure:  c.RuntimeAgentLastFailure(),
		LastReportedAt:           clock.CopyTime(c.lastReportedAt),
		CreatedAt:                c.createdAt,
		UpdatedAt:                c.updatedAt,
		DeletedAt:                clock.CopyTime(c.deletedAt),
	}
}

func (c *Cluster) checkActive() error {
	if c.Archived() {
		return fmt.Errorf("%w: cluster %s", ErrArchived, c.ID())
	}
	return nil
}

// Update changes an active Cluster's display name. Its slug and runtime do
// not change, so Targets that name the slug keep resolving.
func (c *Cluster) Update(props UpdateClusterProps) error {
	if err := c.checkActive(); err != nil {
		return err
	}
	if props.DisplayName != nil {
		if err := validateDisplayName(*props.DisplayName); err != nil {
			return err
		}
	}

	changed := set(&c.displayName, props.DisplayName)
	c.updatedAt = clock.Now()
	if changed {
		c.RecordEvent(ClusterUpdated{c.Snapshot()})
	}
	return nil
}

// AssignRuntimeAgent makes principalID the Cluster's runtime agent, replacing any
// earlier one. A new runtime agent has reported nothing, so the previous runtime agent's
// capabilities, liveness, and failure are cleared. Only this runtime agent may report
// on the Cluster and its Targets.
func (c *Cluster) AssignRuntimeAgent(principalID string) error {
	if err := c.checkActive(); err != nil {
		return err
	}
	if principalID == "" {
		return NewErrInvalidInput("a runtime agent principal ID is required")
	}
	previous := c.runtimeAgentPrincipalID
	c.runtimeAgentPrincipalID = &principalID
	c.runtimeAgentCapabilities = map[string]any{}
	c.runtimeAgentLastFailure = nil
	c.lastReportedAt = nil
	c.updatedAt = clock.Now()
	if !equalPtr(previous, &principalID) {
		c.RecordEvent(ClusterRuntimeAgentAssigned{Cluster: c.Snapshot(), PreviousRuntimeAgentPrincipalID: previous})
	}
	return nil
}

// UnassignRuntimeAgent removes an active Cluster's runtime agent.
func (c *Cluster) UnassignRuntimeAgent() error {
	if err := c.checkActive(); err != nil {
		return err
	}
	if c.runtimeAgentPrincipalID != nil {
		previous := *c.runtimeAgentPrincipalID
		c.runtimeAgentPrincipalID = nil
		c.runtimeAgentCapabilities = map[string]any{}
		c.runtimeAgentLastFailure = nil
		c.lastReportedAt = nil
		c.updatedAt = clock.Now()
		c.RecordEvent(ClusterRuntimeAgentUnassigned{Cluster: c.Snapshot(), PreviousRuntimeAgentPrincipalID: previous})
	}
	return nil
}

// RecordHeartbeat notes that the Cluster's runtime agent is in contact and records
// the cluster-wide facts it reported. It is refused for any principal but the
// assigned runtime agent. It does not change UpdatedAt, which tracks changes to the
// Cluster's configuration, and records no event: contact is not a change.
func (c *Cluster) RecordHeartbeat(runtimeAgentPrincipalID string, capabilities map[string]any) error {
	if err := c.checkActive(); err != nil {
		return err
	}
	if c.runtimeAgentPrincipalID == nil || *c.runtimeAgentPrincipalID != runtimeAgentPrincipalID {
		return fmt.Errorf("%w: %s does not serve cluster %s", ErrNotRuntimeAgent, runtimeAgentPrincipalID, c.ID())
	}
	copied, err := copyCapabilities(capabilities)
	if err != nil {
		return err
	}
	c.runtimeAgentCapabilities = copied
	now := clock.Now()
	c.lastReportedAt = &now
	return nil
}

// RecordRuntimeAgentFailure notes a refused enrolment for the Cluster, so the person
// enrolling can see why. It records no event and does not change UpdatedAt:
// the other Cluster's slug is for the operator, not a configuration change.
func (c *Cluster) RecordRuntimeAgentFailure(reason string) error {
	if err := c.checkActive(); err != nil {
		return err
	}
	if reason == "" || len(reason) > maxRuntimeAgentFailureReasonLength {
		return NewErrInvalidInput(fmt.Sprintf("a runtime agent failure reason must be 1-%d characters", maxRuntimeAgentFailureReasonLength))
	}
	c.runtimeAgentLastFailure = &RuntimeAgentFailure{Reason: reason, At: clock.Now()}
	return nil
}

// Archive soft-deletes the Cluster and clears its runtime agent. It returns the
// principal it cleared, if any, so the service can suspend it in IAM.
// Archiving an archived Cluster does nothing.
func (c *Cluster) Archive() *string {
	if c.Archived() {
		return nil
	}
	previous := copyString(c.runtimeAgentPrincipalID)
	now := clock.Now()
	c.deletedAt = &now
	c.updatedAt = now
	c.runtimeAgentPrincipalID = nil
	c.runtimeAgentCapabilities = map[string]any{}
	c.runtimeAgentLastFailure = nil
	c.lastReportedAt = nil
	c.RecordEvent(ClusterArchived{c.Snapshot()})
	return previous
}

// Restore undoes Archive. A restored Cluster has no runtime agent until a new
// enrolment token is redeemed. Restoring an active Cluster does nothing.
func (c *Cluster) Restore() {
	if c.Archived() {
		c.deletedAt = nil
		c.updatedAt = clock.Now()
		c.RecordEvent(ClusterRestored{c.Snapshot()})
	}
}

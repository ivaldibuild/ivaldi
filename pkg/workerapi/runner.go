package workerapi

import (
	"encoding/json"
	"time"
)

// RedeemEnrolment exchanges a one-time enrolment token for a credential.
type RedeemEnrolment struct {
	Token string `json:"token"`
}

// EnrolledWorker is what a worker gets for its enrolment token.
type EnrolledWorker struct {
	WorkerPoolID        string `json:"worker_pool_id"`
	OrganizationID      string `json:"organization_id"`
	WorkloadPrincipalID string `json:"workload_principal_id"`
	WorkerCredential
}

// WorkerCredential is a worker's bearer credential, from enrolment or renewal.
type WorkerCredential struct {
	CredentialID  string     `json:"credential_id"`
	WorkloadToken string     `json:"workload_token"`
	ExpiresAt     *time.Time `json:"expires_at"`
}

// ModelRoute names a combination supported by one worker. An empty provider
// lets the harness select the protocol from the Agent's model (OpenCode).
type ModelRoute struct {
	// OwnerPrincipalID is set only for a personal Claude subscription.
	OwnerPrincipalID string `json:"owner_principal_id,omitempty" maxLength:"30"`
	Harness          string `json:"harness" maxLength:"64"`
	Provider         string `json:"provider" maxLength:"64"`
	Credential       string `json:"credential" maxLength:"255"`
}

// Heartbeat replaces the entire set of supported versions for each message type.
type Heartbeat struct {
	ModelRoutes      *[]ModelRoute      `json:"model_routes,omitempty" maxItems:"128" doc:"Supported combinations of harness, provider and credential. Older workers only run OpenCode."`
	ActiveSessionIDs *[]string          `json:"active_session_ids,omitempty" doc:"Renew only these held Sessions. Send an empty list after restart. Omission renews all held leases."`
	FreeSlots        *int32             `json:"free_slots,omitempty" minimum:"0" doc:"Available Session slots. Zero means busy."`
	WorkerVersion    string             `json:"worker_version" minLength:"1" maxLength:"255"`
	Contracts        map[string][]int32 `json:"contracts" doc:"Supported positive contract versions keyed by message type"`
	Outbound         string             `json:"outbound,omitempty" enum:"blocked,open" doc:"Whether the worker's sandboxes reach the internet directly (open) or only through its proxy (blocked). Omitted without a sandbox provider."`
	ModelCredentials *[]string          `json:"model_credentials,omitempty" maxItems:"64" doc:"Names of the model credentials configured on the worker, never their values"`
	PoolKeys         *PoolKeysReport    `json:"pool_keys,omitempty" doc:"The keys the worker uses. Omitted by a worker that cannot read a Worker Pool's keys."`
}

// Values of Heartbeat.Outbound.
const (
	OutboundBlocked = "blocked"
	OutboundOpen    = "open"
)

// RunnerIntervals tells a worker how often to heartbeat and how long to hold
// an inbox poll.
type RunnerIntervals struct {
	HeartbeatIntervalSeconds int `json:"heartbeat_interval_seconds"`
	InboxWaitSeconds         int `json:"inbox_wait_seconds"`
	// PoolKeysRevision tells a worker to read its pool's keys again when it
	// differs from the one it has.
	PoolKeysRevision string `json:"pool_keys_revision" doc:"The revision of the Worker Pool's keys; empty when it has none"`
}

// Message is one inbox message. Its ID is stable across retries and upgrades.
// Sequence is the cursor for this delivery and may advance when support for a
// held message returns.
type Message struct {
	ID              string          `json:"id"`
	Sequence        int64           `json:"sequence"`
	Type            string          `json:"type"`
	ContractVersion int32           `json:"contract_version"`
	Body            json.RawMessage `json:"body"`
	ExpiresAt       time.Time       `json:"expires_at"`
}

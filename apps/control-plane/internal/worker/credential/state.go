package credential

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// State is what the worker keeps between restarts. Without a WorkloadToken it
// holds no credential: the worker never enrolled, or its credential was lost.
type State struct {
	OrganizationID      string     `json:"organization_id,omitempty"`
	WorkerPoolID        string     `json:"worker_pool_id,omitempty"`
	WorkloadPrincipalID string     `json:"workload_principal_id,omitempty"`
	CredentialID        string     `json:"credential_id,omitempty"`
	WorkloadToken       string     `json:"workload_token,omitempty"`
	ExpiresAt           *time.Time `json:"expires_at,omitempty"`
	// IssuedAt is when the worker received the credential, by its own clock.
	// Renewal is scheduled from it.
	IssuedAt time.Time `json:"issued_at,omitzero"`
	// EnrolmentTokenSHA256 identifies the last enrolment token the control
	// plane answered, so the worker never sends one twice.
	EnrolmentTokenSHA256 string `json:"enrolment_token_sha256,omitempty"`
}

func (s State) hasCredential() bool { return s.WorkloadToken != "" }

func (s State) withoutCredential() State {
	return State{EnrolmentTokenSHA256: s.EnrolmentTokenSHA256}
}

// String leaves the token out, so formatting a State never prints it.
func (s State) String() string {
	return fmt.Sprintf("worker %s in pool %s, credential %s", s.WorkloadPrincipalID, s.WorkerPoolID, s.CredentialID)
}

func (s State) GoString() string { return s.String() }

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

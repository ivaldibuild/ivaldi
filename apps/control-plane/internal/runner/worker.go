package runner

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// WorkAvailable is the message that tells a worker a Session is waiting. A
// worker with a sandbox provider advertises it; one without cannot run
// Sessions.
const WorkAvailable = "work_available"

// Answer is the message that carries a person's answer to a Session's
// question. A worker that advertises it keeps a waiting Session until then.
// Version 2 carries a decision on a Session's plan.
const Answer = "answer"

// Outbound says whether a pool's sandboxes can reach the internet other than
// through Ivaldi's egress proxy.
type Outbound string

const (
	OutboundBlocked Outbound = "blocked"
	OutboundOpen    Outbound = "open"
	OutboundUnknown Outbound = "unknown"
)

// WorkerReport is what a worker's last heartbeat said.
type WorkerReport struct {
	PrincipalID  string
	Version      string
	HeartbeatAt  time.Time
	RunsSessions bool
	TakesAnswers bool
	TakesPlans   bool // it waits for a decision on a Session's plan
	// ContinuesPullRequests says that it can work on a branch that exists.
	ContinuesPullRequests bool
	FreeSlots             *int32
	Outbound              Outbound
	ModelCredentials      *[]string
	ModelRoutes           *[]workerapi.ModelRoute
	PoolKeys              *workerapi.PoolKeysReport
}

// Worker is an enrolled worker of a pool, with what it last reported.
type Worker struct {
	ModelRoutes *[]workerapi.ModelRoute `json:"model_routes,omitempty"`
	TakesPlans  bool                    `json:"takes_plans,omitempty"`
	ID          string                  `json:"id"`
	DisplayName string                  `json:"display_name"`
	EnrolledAt  time.Time               `json:"enrolled_at"`
	// Online means that a heartbeat arrived recently enough to be given work.
	Online       bool       `json:"online" doc:"Whether the worker reported recently enough to be given work"`
	LastReportAt *time.Time `json:"last_report_at"`
	Version      string     `json:"version"`
	RunsSessions bool       `json:"runs_sessions" doc:"False when the worker has no sandbox provider set up"`
	FreeSlots    *int32     `json:"free_slots" doc:"Sessions the worker can take now; null when it does not say"`
	Outbound     Outbound   `json:"outbound" enum:"blocked,open,unknown"`
	// ModelCredentials are names, never the credentials.
	ModelCredentials *[]string `json:"model_credentials" doc:"Names of the model credentials set up on the worker; null when it does not say"`
	// PoolKeys never carries a key.
	PoolKeys *workerapi.PoolKeysReport `json:"pool_keys" doc:"The keys the worker uses and whether it has each; null for a worker that cannot read the pool's keys and needs an update"`
}

// Available reports whether the worker can be given Sessions.
func (w Worker) Available() bool { return w.Online && w.RunsSessions }

// lacksSandboxKey reports whether the worker said that it has no key for its
// sandbox provider.
func lacksSandboxKey(keys *workerapi.PoolKeysReport) bool {
	return keys != nil && slices.ContainsFunc(keys.Keys, func(k workerapi.PoolKeyStatus) bool {
		return k.Purpose == workerapi.PoolKeySandboxProvider && !k.Ready
	})
}

type PoolRoute struct {
	workerapi.ModelRoute
	TakesPlans bool  `json:"takes_plans"`
	FreeSlots  int32 `json:"free_slots"`
}

// Routes expands a legacy heartbeat into OpenCode routes. A nil credential
// report predates credential advertising and may serve any OpenCode Agent.
func (r WorkerReport) Routes() []workerapi.ModelRoute {
	if lacksSandboxKey(r.PoolKeys) {
		return nil
	}
	if r.ModelRoutes != nil {
		return *r.ModelRoutes
	}
	if r.ModelCredentials == nil {
		return []workerapi.ModelRoute{{Harness: "opencode"}}
	}
	var routes []workerapi.ModelRoute
	for _, name := range *r.ModelCredentials {
		routes = append(routes, workerapi.ModelRoute{Harness: "opencode", Credential: name})
	}
	return routes
}

func (r WorkerReport) Supports(harness, model, credential, owner string) bool {
	provider, _, _ := strings.Cut(model, "/")
	return slices.ContainsFunc(r.Routes(), func(m workerapi.ModelRoute) bool {
		return m.OwnerPrincipalID == owner && m.Harness == harness && (m.Provider == "" || m.Provider == provider) && (m.Credential == "" || m.Credential == credential)
	})
}

// PoolSummary is what someone starting or watching a Session needs to know
// about the pool that runs it.
type PoolSummary struct {
	Routes          []PoolRoute `json:"routes,omitempty" doc:"Combinations available together on at least one worker"`
	ID              string      `json:"id"`
	DisplayName     string      `json:"display_name"`
	SandboxProvider string      `json:"sandbox_provider"`
	OnlineWorkers   int         `json:"online_workers" doc:"Workers that can be given Sessions now"`
	FreeSlots       *int32      `json:"free_slots" doc:"Sessions the pool can take now; null when a worker does not say"`
	NoSandboxKey    bool        `json:"no_sandbox_key" doc:"Whether every available worker is without the sandbox provider's key, so that none can start a Session"`
	Outbound        Outbound    `json:"outbound" enum:"blocked,open,unknown" doc:"Whether sandboxes can reach the internet other than through the egress proxy"`
	// ModelCredentials are the names every available worker has.
	ModelCredentials *[]string `json:"model_credentials" doc:"Names of the model credentials every available worker has; null when one does not say"`
}

// Summarize keeps route availability per worker alongside the pool totals.
// Older clients still get the credentials shared by every available worker.
func Summarize(p *WorkerPool, workers []Worker) PoolSummary {
	out := PoolSummary{
		ID:              p.ID(),
		DisplayName:     p.DisplayName(),
		SandboxProvider: p.SandboxProvider(),
		Outbound:        OutboundUnknown,
	}
	var available []Worker
	for _, w := range workers {
		if w.Available() {
			available = append(available, w)
		}
	}
	for _, w := range available {
		report := WorkerReport{ModelRoutes: w.ModelRoutes, ModelCredentials: w.ModelCredentials, PoolKeys: w.PoolKeys}
		for _, route := range report.Routes() {
			item := PoolRoute{ModelRoute: route, TakesPlans: w.TakesPlans}
			if w.FreeSlots != nil {
				item.FreeSlots = *w.FreeSlots
			}
			out.Routes = append(out.Routes, item)
		}
	}
	out.OnlineWorkers = len(available)
	if len(available) == 0 {
		return out
	}
	out.FreeSlots = freeSlots(available)
	out.NoSandboxKey = !slices.ContainsFunc(available, func(w Worker) bool { return !lacksSandboxKey(w.PoolKeys) })
	out.Outbound = outbound(available)
	out.ModelCredentials = sharedCredentials(available)
	return out
}

func freeSlots(workers []Worker) *int32 {
	var total int32
	for _, w := range workers {
		if w.FreeSlots == nil {
			return nil
		}
		total += *w.FreeSlots
	}
	return &total
}

// outbound is open when any worker's is: a Session may land there.
func outbound(workers []Worker) Outbound {
	all := OutboundBlocked
	for _, w := range workers {
		switch w.Outbound {
		case OutboundOpen:
			return OutboundOpen
		case OutboundUnknown:
			all = OutboundUnknown
		}
	}
	return all
}

func sharedCredentials(workers []Worker) *[]string {
	shared := []string{}
	for i, w := range workers {
		if w.ModelCredentials == nil {
			return nil
		}
		if i == 0 {
			shared = append(shared, *w.ModelCredentials...)
			continue
		}
		shared = slices.DeleteFunc(shared, func(name string) bool {
			return !slices.Contains(*w.ModelCredentials, name)
		})
	}
	return &shared
}

// CredentialModels are the models that a model credential's key can use, as its
// provider lists them; the worker shares its definition.
type CredentialModels = workerapi.CredentialModels

// MergeModels joins what several workers reported. A model is listed when any
// worker lists it, because workers of a pool can hold different keys under one
// name, and the first worker's order wins.
func MergeModels(reports [][]CredentialModels) []CredentialModels {
	merged := []CredentialModels{}
	positions := make(map[string]int)
	seen := make(map[[2]string]bool)
	for _, report := range reports {
		for _, listed := range report {
			at, known := positions[listed.Credential]
			if !known {
				at = len(merged)
				positions[listed.Credential] = at
				merged = append(merged, CredentialModels{Credential: listed.Credential})
			}
			for _, model := range listed.Models {
				if key := [2]string{listed.Credential, model}; !seen[key] {
					seen[key] = true
					merged[at].Models = append(merged[at].Models, model)
				}
			}
		}
	}
	slices.SortFunc(merged, func(a, b CredentialModels) int { return cmp.Compare(a.Credential, b.Credential) })
	return merged
}

// WorkerReader reads a pool's workers. It does not authorize.
type WorkerReader interface {
	// PoolWorkers returns the pool's active workers, online ones first.
	PoolWorkers(ctx context.Context, organizationID, poolID string) ([]Worker, error)
	// PoolModels returns the models that the pool's online workers can use.
	PoolModels(ctx context.Context, organizationID, poolID string) ([]CredentialModels, error)
}

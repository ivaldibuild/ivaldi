package worker

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// The paths the health server answers.
const (
	HealthPath = "/healthz"
	ReadyPath  = "/readyz"
)

// readiness is what /readyz reports. Every condition starts unmet.
type readiness struct {
	mu       sync.Mutex
	enrolled bool
	polling  bool
	// beatUntil is when the last successful heartbeat goes stale.
	beatUntil time.Time
}

func (r *readiness) setEnrolled(ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enrolled = ok
}

func (r *readiness) setPolling(ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.polling = ok
}

// beat records a heartbeat. Like the control plane, which stops giving a
// silent worker Sessions, it allows for three intervals.
func (r *readiness) beat(interval time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.beatUntil = time.Now().Add(3 * interval)
}

func (r *readiness) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enrolled, r.polling, r.beatUntil = false, false, time.Time{}
}

func (r *readiness) unmet() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	if !r.enrolled {
		out = append(out, "enrolled")
	}
	if !time.Now().Before(r.beatUntil) {
		out = append(out, "heartbeat")
	}
	if !r.polling {
		out = append(out, "inbox")
	}
	return out
}

func (r *readiness) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+HealthPath, func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET "+ReadyPath, func(rw http.ResponseWriter, _ *http.Request) {
		unmet := r.unmet()
		if len(unmet) == 0 {
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(rw).Encode(map[string][]string{"unmet": unmet})
	})
	return mux
}

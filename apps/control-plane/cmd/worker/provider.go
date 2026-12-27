//go:build !local

package worker

import "github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"

// defaultProvider is nil: a worker with no provider set up runs no Sessions.
func defaultProvider() sandbox.Provider { return nil }

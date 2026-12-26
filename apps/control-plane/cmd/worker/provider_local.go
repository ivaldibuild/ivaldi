//go:build local

package worker

import (
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/local"
)

// defaultProvider runs Sessions in containers on this machine, for tests. No
// released binary is built with this tag, because containers share the host's
// kernel.
func defaultProvider() sandbox.Provider { return local.Provider{} }

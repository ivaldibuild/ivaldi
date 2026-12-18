package config

import (
	"encoding/pem"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// Platform configures the components that serve every Organization (ADR
// 0015). It is their only source: bootstrap creates, updates, and suspends
// platform workloads to match it on every start.
type Platform struct {
	Workloads []PlatformWorkload `yaml:"workloads"`
	// GatewayPublicKeys is a PEM bundle of public keys the gateway signs its
	// requests with, for a deployment configured by environment variables
	// alone. It is shorthand for a gateway entry in Workloads, and setting
	// both is an error.
	GatewayPublicKeys string `yaml:"-" env:"IVALDI_PLATFORM_GATEWAY_PUBLIC_KEYS"`
}

// PlatformWorkload is one platform workload, such as the gateway.
type PlatformWorkload struct {
	// Name identifies it among platform workloads; it is kept across starts.
	Name string `yaml:"name"`
	// Component is what it is, such as gateway.
	Component string `yaml:"component"`
	// PublicKeyFiles hold the PEM public keys it signs requests with. Listing
	// a second key and then removing the first rotates it.
	PublicKeyFiles []string `yaml:"public_key_files"`
	// PublicKeyPEM is a PEM bundle of the same public keys, for deployments
	// configured by environment variables alone.
	PublicKeyPEM string `yaml:"-"`
}

// ResolveWorkloads returns the configured workloads, adding the gateway when
// its public keys come from the environment.
func (p Platform) ResolveWorkloads() ([]PlatformWorkload, error) {
	workloads := slices.Clone(p.Workloads)
	if p.GatewayPublicKeys == "" {
		return workloads, nil
	}
	for _, w := range workloads {
		if w.Name == "gateway" {
			return nil, fmt.Errorf("platform.gateway_public_keys cannot be set with a gateway entry in platform.workloads")
		}
	}
	return append(workloads, PlatformWorkload{
		Name:         "gateway",
		Component:    "gateway",
		PublicKeyPEM: p.GatewayPublicKeys,
	}), nil
}

// PublicKeys reads the workload's public keys, DER-encoded (PKIX).
func (w PlatformWorkload) PublicKeys() ([][]byte, error) {
	keys := make([][]byte, 0, len(w.PublicKeyFiles))
	for _, path := range w.PublicKeyFiles {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("platform.workloads %s: %w", w.Name, err)
		}
		public, err := identity.ParseWorkloadPublicKeyPEM(b)
		if err != nil {
			return nil, fmt.Errorf("platform.workloads %s: %s: %w", w.Name, path, err)
		}
		der, err := identity.MarshalWorkloadPublicKeyDER(public)
		if err != nil {
			return nil, fmt.Errorf("platform.workloads %s: %s: %w", w.Name, path, err)
		}
		keys = append(keys, der)
	}
	if w.PublicKeyPEM != "" {
		inline, err := parseWorkloadPublicKeyBundle(w.Name, w.PublicKeyPEM)
		if err != nil {
			return nil, err
		}
		keys = append(keys, inline...)
	}
	return keys, nil
}

func parseWorkloadPublicKeyBundle(workload, bundle string) ([][]byte, error) {
	var keys [][]byte
	rest := []byte(bundle)
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = remaining
		public, err := identity.ParseWorkloadPublicKeyPEM(pem.EncodeToMemory(block))
		if err != nil {
			return nil, fmt.Errorf("platform.workloads %s: %w", workload, err)
		}
		der, err := identity.MarshalWorkloadPublicKeyDER(public)
		if err != nil {
			return nil, fmt.Errorf("platform.workloads %s: %w", workload, err)
		}
		keys = append(keys, der)
	}
	if len(keys) == 0 || strings.TrimSpace(string(rest)) != "" {
		return nil, fmt.Errorf("platform.workloads %s: expected a PEM \"PUBLIC KEY\" block", workload)
	}
	return keys, nil
}

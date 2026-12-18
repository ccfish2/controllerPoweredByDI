package proxy

import (
	"context"
	"net/http"
	"strings"
	"time"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
)

type Manager struct {
	AdminAddress string
	Client       *http.Client
}

func NewManager(adminAddress string) *Manager {
	if adminAddress == "" {
		adminAddress = "http://127.0.0.1:9901"
	}
	return &Manager{AdminAddress: strings.TrimRight(adminAddress, "/"), Client: &http.Client{Timeout: 2 * time.Second}}
}

// Prepare is intentionally a no-op for standard Kubernetes NetworkPolicy:
// those policies are L3/L4 and are enforced by nftables. The Proxy Manager
// owns Envoy configuration for future L7 policy sources. Envoy Admin remains
// loopback-only and is not exposed to the cluster.
func (m *Manager) Prepare(ctx context.Context, config sharednp.NodePolicyConfig) error {
	// Standard Kubernetes NetworkPolicy is L3/L4 and is enforced by nftables.
	// Envoy is optional for this first slice; do not make L3/L4 enforcement
	// depend on sidecar startup. The xDS/L7 implementation will add explicit
	// proxy resources to the shared desired-state contract.
	_ = ctx
	_ = config
	return nil
}

func (m *Manager) Commit(context.Context, sharednp.NodePolicyConfig) error { return nil }

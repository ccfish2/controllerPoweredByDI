// Package nodeagent contains the node-local desired-state reconciler.
package nodeagent

import (
	"context"
	"fmt"
	"sync"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
)

// ProxyManager prepares Envoy configuration before packet redirection changes,
// then commits removals only after the selected packet-enforcement backend has switched.
type ProxyManager interface {
	Prepare(context.Context, sharednp.NodePolicyConfig) error
	Commit(context.Context, sharednp.NodePolicyConfig) error
}

// EnforcementBackend applies the node-specific L3/L4 policy snapshot. Exactly
// one backend (eBPF or nftables) is selected for a Node Agent process.
type EnforcementBackend interface {
	Apply(context.Context, sharednp.NodePolicyConfig) error
}

type Agent struct {
	nodeName string
	proxy    ProxyManager
	backend  EnforcementBackend

	mu              sync.Mutex
	appliedRevision string
}

func New(nodeName string, proxy ProxyManager, backend EnforcementBackend) (*Agent, error) {
	if nodeName == "" {
		return nil, fmt.Errorf("node name is required")
	}
	if proxy == nil {
		return nil, fmt.Errorf("proxy manager is required")
	}
	if backend == nil {
		return nil, fmt.Errorf("enforcement backend is required")
	}
	return &Agent{nodeName: nodeName, proxy: proxy, backend: backend}, nil
}

// Apply reconciles a complete node snapshot. The proxy is prepared first so
// newly redirected traffic never targets an unconfigured listener. The selected
// enforcement backend switches packet policy next; proxy cleanup happens last.
// Backends must be idempotent.
func (a *Agent) Apply(ctx context.Context, config sharednp.NodePolicyConfig) error {
	if config.NodeName != a.nodeName {
		return fmt.Errorf("received config for node %q, agent is %q", config.NodeName, a.nodeName)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if config.Revision == "" {
		return fmt.Errorf("config revision is required")
	}
	if config.Revision == a.appliedRevision {
		return nil
	}
	if err := a.proxy.Prepare(ctx, config); err != nil {
		return fmt.Errorf("prepare proxy config: %w", err)
	}
	if err := a.backend.Apply(ctx, config); err != nil {
		return fmt.Errorf("apply enforcement backend config: %w", err)
	}
	if err := a.proxy.Commit(ctx, config); err != nil {
		return fmt.Errorf("commit proxy config: %w", err)
	}
	a.appliedRevision = config.Revision
	return nil
}

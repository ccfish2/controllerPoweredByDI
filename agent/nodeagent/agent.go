// Package nodeagent contains the node-local desired-state reconciler.
package nodeagent

import (
	"context"
	"fmt"
	"sync"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
)

// ProxyManager prepares Envoy configuration before packet redirection changes,
// then commits removals only after nftables has switched to the new snapshot.
type ProxyManager interface {
	Prepare(context.Context, sharednp.NodePolicyConfig) error
	Commit(context.Context, sharednp.NodePolicyConfig) error
}

type NFTablesManager interface {
	Apply(context.Context, sharednp.NodePolicyConfig) error
}

type Agent struct {
	nodeName string
	proxy    ProxyManager
	nft      NFTablesManager

	mu              sync.Mutex
	appliedRevision string
}

func New(nodeName string, proxy ProxyManager, nft NFTablesManager) (*Agent, error) {
	if nodeName == "" {
		return nil, fmt.Errorf("node name is required")
	}
	if proxy == nil {
		return nil, fmt.Errorf("proxy manager is required")
	}
	if nft == nil {
		return nil, fmt.Errorf("nftables manager is required")
	}
	return &Agent{nodeName: nodeName, proxy: proxy, nft: nft}, nil
}

// Apply reconciles a complete node snapshot. The proxy is prepared first so
// newly redirected traffic never targets an unconfigured listener. nftables
// switches traffic next; proxy cleanup happens last. Backends must be idempotent.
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
	if err := a.nft.Apply(ctx, config); err != nil {
		return fmt.Errorf("apply nftables config: %w", err)
	}
	if err := a.proxy.Commit(ctx, config); err != nil {
		return fmt.Errorf("commit proxy config: %w", err)
	}
	a.appliedRevision = config.Revision
	return nil
}

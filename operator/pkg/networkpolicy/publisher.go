package networkpolicy

import (
	"context"
	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
)

// NodeConfigPublisher is implemented by the controller-to-agent transport.
// Reconciliation remains independent of gRPC connection management.
type NodeConfigPublisher interface {
	Publish(context.Context, sharednp.NodePolicyConfig) error
}

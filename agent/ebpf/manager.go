// Package ebpf will contain the eBPF L3/L4 enforcement backend. The manager
// intentionally fails closed until program loading, map reconciliation and hook
// attachment are implemented; it must never silently fall back to nftables.
package ebpf

import (
	"context"
	"errors"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
)

var ErrNotImplemented = errors.New("eBPF enforcement backend is not implemented yet")

type Manager struct{}

func NewManager() *Manager { return &Manager{} }

func (*Manager) Apply(context.Context, sharednp.NodePolicyConfig) error {
	return ErrNotImplemented
}

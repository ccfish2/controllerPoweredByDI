package ebpf

import (
	"context"
	"testing"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/stretchr/testify/require"
)

func TestManagerFailsClosedUntilImplemented(t *testing.T) {
	manager := NewManager()
	err := manager.Apply(context.Background(), sharednp.NodePolicyConfig{
		NodeName: "worker-a",
		Revision: "test-revision",
	})
	require.ErrorIs(t, err, ErrNotImplemented)
}

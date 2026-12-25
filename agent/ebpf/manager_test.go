package ebpf

import (
	"context"
	"testing"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/stretchr/testify/require"
)

func TestValidatePolicySnapshotRejectsNonEmptyPolicyUntilCompilerIsAvailable(t *testing.T) {
	err := validatePolicySnapshot(sharednp.NodePolicyConfig{
		NodeName: "worker-a", Revision: "revision-1",
		Policies: []sharednp.Policy{{Namespace: "apps", Name: "deny-all"}},
	})
	require.ErrorIs(t, err, ErrPolicyTranslationNotImplemented)
}

func TestManagerEmptySnapshotRequiresCOREEObject(t *testing.T) {
	manager := NewManager()
	manager.ObjectPath = t.TempDir() + "/missing.o"
	err := manager.Apply(context.Background(), sharednp.NodePolicyConfig{NodeName: "worker-a", Revision: "revision-1"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "CO-RE eBPF object")
}

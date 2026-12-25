package ebpf

import (
	"context"
	"testing"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/stretchr/testify/require"
	networkingv1 "k8s.io/api/networking/v1"
)

func TestCompileSnapshotStandardIngress(t *testing.T) {
	cfg := sharednp.NodePolicyConfig{Policies: []sharednp.Policy{{
		Source: "KubernetesNetworkPolicy", Namespace: "apps", Name: "web",
		PolicyTypes:     []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		SelectedPods:    []sharednp.PodReference{{PodIP: "10.244.1.10"}},
		CompiledIngress: []sharednp.CompiledIngressRule{{FromIPs: []string{"10.244.2.0/24"}, Ports: []sharednp.CompiledPort{{Protocol: "TCP", Port: 8080}}}},
	}}}
	eps, rules, err := compileSnapshot(cfg, 7)
	require.NoError(t, err)
	require.Len(t, eps, 1)
	for _, v := range eps {
		require.Equal(t, uint32(endpointIngressIsolated), v.Flags)
	}
	epKey, err := makeIPKey("10.244.1.10", 7)
	require.NoError(t, err)
	require.Len(t, rules[epKey], 1)
	r := rules[epKey][0].value
	require.Equal(t, uint32(tierStandard), r.Tier)
	require.Equal(t, uint32(dirIngress), r.Direction)
	require.Equal(t, uint32(4), r.Family)
	require.Equal(t, uint32(24), r.PeerPrefix)
	require.Equal(t, uint32(6), r.Protocol)
	require.Equal(t, uint32(8080), r.PortStart)
	require.Equal(t, [16]byte{10, 244, 2, 0}, r.Peer) // IPv4 prefixes occupy the first four bytes.
}

func TestCompileSnapshotAdminAndBaselineActions(t *testing.T) {
	cfg := sharednp.NodePolicyConfig{Policies: []sharednp.Policy{
		{Source: "Baseline", Name: "baseline", Priority: 10, SelectedPods: []sharednp.PodReference{{PodIP: "10.0.0.10"}}, AdminIngress: []sharednp.CompiledAdminRule{{Action: "Deny", AllPeers: true, RuleIndex: 0}}},
		{Source: "Admin", Name: "admin", Priority: 2, SelectedPods: []sharednp.PodReference{{PodIP: "10.0.0.10"}}, AdminIngress: []sharednp.CompiledAdminRule{{Action: "Pass", AllPeers: true, RuleIndex: 0}}},
	}}
	_, rules, err := compileSnapshot(cfg, 1)
	require.NoError(t, err)
	epKey, err := makeIPKey("10.0.0.10", 1)
	require.NoError(t, err)
	require.Len(t, rules[epKey], 2)
	require.Equal(t, uint32(tierAdmin), rules[epKey][0].value.Tier)
	require.Equal(t, uint32(actionPass), rules[epKey][0].value.Action)
	require.Equal(t, uint32(tierBaseline), rules[epKey][1].value.Tier)
	require.Equal(t, uint32(actionDeny), rules[epKey][1].value.Action)
}

func TestCompileSnapshotNamedPortDoesNotBecomeWildcard(t *testing.T) {
	cfg := sharednp.NodePolicyConfig{Policies: []sharednp.Policy{{
		Source: "Admin", Name: "named-port", SelectedPods: []sharednp.PodReference{{PodIP: "10.0.0.10"}},
		AdminEgress: []sharednp.CompiledAdminRule{{
			Action: "Accept", Peers: []string{"10.0.0.20"}, HasNamedPorts: true,
			PeerPorts: map[string][]sharednp.CompiledPort{},
		}},
	}}}
	_, rules, err := compileSnapshot(cfg, 1)
	require.NoError(t, err)
	require.Empty(t, rules)
}

func TestCompileSnapshotRejectsUnsupportedNetworkPolicyEgress(t *testing.T) {
	err := validatePolicySnapshot(sharednp.NodePolicyConfig{Policies: []sharednp.Policy{{
		Namespace: "apps", Name: "egress", PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
	}}})
	require.ErrorContains(t, err, "egress enforcement is not supported")
}

func TestManagerEmptySnapshotRequiresCOREEObject(t *testing.T) {
	manager := NewManager()
	manager.ObjectPath = t.TempDir() + "/missing.o"
	err := manager.Apply(context.Background(), sharednp.NodePolicyConfig{NodeName: "worker-a", Revision: "revision-1"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "CO-RE eBPF object")
}

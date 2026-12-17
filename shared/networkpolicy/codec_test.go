package networkpolicy

import (
	"testing"

	"github.com/stretchr/testify/require"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNodePolicyConfigProtocolRoundTrip(t *testing.T) {
	want := NodePolicyConfig{NodeName: "worker-a", Revision: "sha256:abc123", Policies: []Policy{{
		Namespace: "apps", Name: "allow-dns",
		PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "client"}},
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
	}}}
	wire, err := EncodeConfig(want)
	require.NoError(t, err)
	got, err := DecodeConfig(wire)
	require.NoError(t, err)
	require.Equal(t, ProtocolVersion, got.APIVersion)
	require.Equal(t, MessageTypeNodePolicyConfig, got.Kind)
	require.Equal(t, want.NodeName, got.NodeName)
	require.Equal(t, want.Revision, got.Revision)
	require.Equal(t, want.Policies, got.Policies)
}

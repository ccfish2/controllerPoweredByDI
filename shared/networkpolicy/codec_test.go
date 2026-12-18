package networkpolicy

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"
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
	envelope := wire.AsMap()
	require.Equal(t, ProtocolVersion, envelope["protocolVersion"])
	require.Equal(t, MessageTypeNodePolicyConfig, envelope["type"])
	require.Equal(t, want.NodeName, envelope["nodeName"])
	require.Equal(t, want.Revision, envelope["revision"])
	payload, ok := envelope["payload"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, ProtocolVersion, payload["apiVersion"])
	require.Equal(t, MessageTypeNodePolicyConfig, payload["kind"])

	got, err := DecodeConfig(wire)
	require.NoError(t, err)
	require.Equal(t, ProtocolVersion, got.APIVersion)
	require.Equal(t, MessageTypeNodePolicyConfig, got.Kind)
	require.Equal(t, want.NodeName, got.NodeName)
	require.Equal(t, want.Revision, got.Revision)
	require.Equal(t, want.Policies, got.Policies)
}

func TestDecodeConfigRejectsEnvelopePayloadMismatch(t *testing.T) {
	wire, err := EncodeConfig(NodePolicyConfig{NodeName: "worker-a", Revision: "rev-1"})
	require.NoError(t, err)
	fields := wire.AsMap()
	fields["revision"] = "rev-2"
	mismatched, err := structpb.NewStruct(fields)
	require.NoError(t, err)

	_, err = DecodeConfig(mismatched)
	require.EqualError(t, err, "envelope and payload metadata do not match")
}

func TestAgentStatusProtocolRoundTrip(t *testing.T) {
	want := AgentStatusMessage{
		NodeName: "worker-a",
		Revision: "rev-1",
		Applied:  true,
		Message:  "",
	}
	wire, err := NewAgentStatus(want.NodeName, want.Revision, want.Applied, want.Message)
	require.NoError(t, err)

	got, err := ParseAgentStatus(wire)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestParseAgentStatusRejectsInvalidAppliedType(t *testing.T) {
	wire, err := structpb.NewStruct(map[string]any{
		"protocolVersion": ProtocolVersion,
		"type":            MessageTypeAgentStatus,
		"nodeName":        "worker-a",
		"revision":        "rev-1",
		"applied":         "true",
		"message":         "",
	})
	require.NoError(t, err)

	_, err = ParseAgentStatus(wire)
	require.EqualError(t, err, "applied must be a boolean")
}

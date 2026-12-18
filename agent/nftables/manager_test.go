package nftables

import (
	"testing"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/stretchr/testify/require"
	networkingv1 "k8s.io/api/networking/v1"
)

func TestCompileDenyAllIngress(t *testing.T) {
	script, err := Compile(sharednp.NodePolicyConfig{NodeName: "worker-a", Policies: []sharednp.Policy{{
		Namespace: "apps", Name: "isolate-client",
		PolicyTypes:  []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		SelectedPods: []sharednp.PodReference{{Namespace: "apps", Name: "client", PodIP: "10.244.1.10"}},
	}}})
	require.NoError(t, err)
	require.Contains(t, script, "flush chain inet dolphin_np forward")
	require.Contains(t, script, "ip daddr 10.244.1.10 drop")
}

func TestCompileRejectsUnsupportedIngressAllowRules(t *testing.T) {
	_, err := Compile(sharednp.NodePolicyConfig{Policies: []sharednp.Policy{{
		Namespace: "apps", Name: "allow-web",
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		Ingress:     []networkingv1.NetworkPolicyIngressRule{{}},
	}}})
	require.ErrorContains(t, err, "ingress allow-rule compilation is not implemented")
}

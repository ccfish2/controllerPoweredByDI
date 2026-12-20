package nftables

import (
	"testing"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/stretchr/testify/require"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

func TestCompileAllowAllIngress(t *testing.T) {
	script, err := Compile(sharednp.NodePolicyConfig{NodeName: "worker-a", Policies: []sharednp.Policy{{
		Namespace: "apps", Name: "allow-all-ingress",
		PodSelector:  metav1.LabelSelector{},
		PolicyTypes:  []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		Ingress:      []networkingv1.NetworkPolicyIngressRule{{}},
		SelectedPods: []sharednp.PodReference{{Namespace: "apps", Name: "nginx", PodIP: "10.244.1.10"}},
	}}})
	require.NoError(t, err)
	require.Equal(t, "flush chain inet dolphin_np forward\n", script)
}

func TestCompileAllowAllIngressOverridesDenyAllPolicy(t *testing.T) {
	script, err := Compile(sharednp.NodePolicyConfig{NodeName: "worker-a", Policies: []sharednp.Policy{
		{
			Namespace:    "apps",
			Name:         "deny-all",
			PolicyTypes:  []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			SelectedPods: []sharednp.PodReference{{Namespace: "apps", Name: "nginx", PodIP: "10.244.1.10"}},
		},
		{
			Namespace:    "apps",
			Name:         "allow-all-ingress",
			PolicyTypes:  []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress:      []networkingv1.NetworkPolicyIngressRule{{}},
			SelectedPods: []sharednp.PodReference{{Namespace: "apps", Name: "nginx", PodIP: "10.244.1.10"}},
		},
	}})
	require.NoError(t, err)
	require.Equal(t, "flush chain inet dolphin_np forward\n", script)
}

func TestCompileRejectsUnsupportedIngressAllowRules(t *testing.T) {
	_, err := Compile(sharednp.NodePolicyConfig{Policies: []sharednp.Policy{{
		Namespace: "apps", Name: "allow-web",
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		Ingress: []networkingv1.NetworkPolicyIngressRule{{
			From: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "10.0.0.0/8"}}},
		}},
	}}})
	require.ErrorContains(t, err, "ingress allow-rule compilation is not implemented")
}

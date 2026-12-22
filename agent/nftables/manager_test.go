package nftables

import (
	"strings"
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
		PodSelector:     metav1.LabelSelector{},
		PolicyTypes:     []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		Ingress:         []networkingv1.NetworkPolicyIngressRule{{}},
		CompiledIngress: []sharednp.CompiledIngressRule{{FromAll: true}},
		SelectedPods:    []sharednp.PodReference{{Namespace: "apps", Name: "nginx", PodIP: "10.244.1.10"}},
	}}})
	require.NoError(t, err)
	require.Contains(t, script, "add rule inet dolphin_np forward jump admin\n")
	require.Contains(t, script, "add rule inet dolphin_np forward jump standard\n")
	require.Contains(t, script, "add rule inet dolphin_np standard ip daddr 10.244.1.10 accept\n")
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
			Namespace:       "apps",
			Name:            "allow-all-ingress",
			PolicyTypes:     []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress:         []networkingv1.NetworkPolicyIngressRule{{}},
			CompiledIngress: []sharednp.CompiledIngressRule{{FromAll: true}},
			SelectedPods:    []sharednp.PodReference{{Namespace: "apps", Name: "nginx", PodIP: "10.244.1.10"}},
		},
	}})
	require.NoError(t, err)
	require.Contains(t, script, "add rule inet dolphin_np standard ip daddr 10.244.1.10 accept\n")
	require.NotContains(t, script, "add rule inet dolphin_np standard ip daddr 10.244.1.10 drop\n")
}

func TestCompileRejectsUnsupportedIngressAllowRules(t *testing.T) {
	_, err := Compile(sharednp.NodePolicyConfig{Policies: []sharednp.Policy{{
		Namespace: "apps", Name: "allow-web",
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		Ingress: []networkingv1.NetworkPolicyIngressRule{{
			From: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "10.0.0.0/8"}}},
		}},
	}}})
	require.ErrorContains(t, err, "uncompiled ingress rules")
}

func TestCompileSelectorIngressTCP80(t *testing.T) {
	script, err := Compile(sharednp.NodePolicyConfig{Policies: []sharednp.Policy{{
		Namespace: "np-enforcement-dev", Name: "allow-from-test-ns",
		PolicyTypes:     []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		Ingress:         []networkingv1.NetworkPolicyIngressRule{{}},
		CompiledIngress: []sharednp.CompiledIngressRule{{FromIPs: []string{"10.244.2.7"}, Ports: []sharednp.CompiledPort{{Protocol: "TCP", Port: 80}}}},
		SelectedPods:    []sharednp.PodReference{{PodIP: "10.244.1.9"}},
	}}})
	require.NoError(t, err)
	require.Contains(t, script, "ip saddr 10.244.2.7 ip daddr 10.244.1.9 tcp dport 80 accept")
	require.Contains(t, script, "ip daddr 10.244.1.9 drop")
}

func TestCompileNoResolvedSelectorSourcesDoesNotBecomeAllowAll(t *testing.T) {
	script, err := Compile(sharednp.NodePolicyConfig{Policies: []sharednp.Policy{{
		Namespace: "apps", Name: "allow-from-empty", PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		Ingress:         []networkingv1.NetworkPolicyIngressRule{{}},
		CompiledIngress: []sharednp.CompiledIngressRule{{FromIPs: []string{}, FromAll: false}},
		SelectedPods:    []sharednp.PodReference{{PodIP: "10.0.0.9"}},
	}}})
	require.NoError(t, err)
	require.NotContains(t, script, "standard ip saddr ")
	require.Contains(t, script, "ip daddr 10.0.0.9 drop")
}

func TestCompileClusterNetworkPolicyTierOrderAndPass(t *testing.T) {
	script, err := Compile(sharednp.NodePolicyConfig{NodeName: "worker-a", Policies: []sharednp.Policy{
		{Source: "Baseline", Priority: 10, Name: "baseline-deny", SelectedPods: []sharednp.PodReference{{PodIP: "10.244.1.10"}}, AdminIngress: []sharednp.CompiledAdminRule{{Action: "Deny", AllPeers: true, RuleIndex: 0}}},
		{Source: "Admin", Priority: 20, Name: "admin-pass", SelectedPods: []sharednp.PodReference{{PodIP: "10.244.1.10"}}, AdminIngress: []sharednp.CompiledAdminRule{{Action: "Pass", Peers: []string{"10.244.2.7"}, RuleIndex: 0}}},
		{Source: "KubernetesNetworkPolicy", Namespace: "apps", Name: "allow", PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}, Ingress: []networkingv1.NetworkPolicyIngressRule{{}}, CompiledIngress: []sharednp.CompiledIngressRule{{FromIPs: []string{"10.244.2.7"}}}, SelectedPods: []sharednp.PodReference{{PodIP: "10.244.1.10"}}},
	}})
	require.NoError(t, err)
	adminPass := strings.Index(script, "admin ip saddr 10.244.2.7 ip daddr 10.244.1.10 return")
	standardAllow := strings.Index(script, "standard ip saddr 10.244.2.7 ip daddr 10.244.1.10 accept")
	baselineDeny := strings.Index(script, "baseline ip saddr 0.0.0.0/0 ip daddr 10.244.1.10 drop")
	require.NotEqual(t, -1, adminPass)
	require.NotEqual(t, -1, standardAllow)
	require.NotEqual(t, -1, baselineDeny)
	require.Less(t, adminPass, standardAllow)
	require.Less(t, standardAllow, baselineDeny)
}

func TestCompileClusterNetworkPolicyEgress(t *testing.T) {
	script, err := Compile(sharednp.NodePolicyConfig{Policies: []sharednp.Policy{{
		Source: "Admin", Priority: 30, Name: "allow-dns-egress",
		SelectedPods: []sharednp.PodReference{{PodIP: "10.244.1.20"}},
		AdminEgress: []sharednp.CompiledAdminRule{{
			Action: "Accept", Peers: []string{"10.244.1.53"},
			Ports:         []sharednp.CompiledPort{{Protocol: "UDP", Port: 53}},
			HasNamedPorts: true,
			PeerPorts:     map[string][]sharednp.CompiledPort{"10.244.1.53": {{Protocol: "TCP", Port: 8443}}},
		}},
	}}})
	require.NoError(t, err)
	require.Contains(t, script, "admin ip saddr 10.244.1.20 ip daddr 10.244.1.53 udp dport 53 accept")
	require.Contains(t, script, "admin ip saddr 10.244.1.20 ip daddr 10.244.1.53 tcp dport 8443 accept")
}

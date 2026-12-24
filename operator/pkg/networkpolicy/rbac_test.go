package networkpolicy

import (
	"os"
	"path/filepath"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"
)

func TestKindEnvClusterRoleGrantsNetworkPolicyCacheAccess(t *testing.T) {
	if !clusterRoleAllows(t, "networking.k8s.io", "networkpolicies", "get", "list", "watch") {
		t.Fatal("ClusterRole must grant get, list, and watch on networking.k8s.io/networkpolicies")
	}
}

func TestKindEnvClusterRoleGrantsClusterNetworkPolicyCacheAccess(t *testing.T) {
	if !clusterRoleAllows(t, "policy.networking.k8s.io", "clusternetworkpolicies", "get", "list", "watch") {
		t.Fatal("ClusterRole must grant get, list, and watch on policy.networking.k8s.io/clusternetworkpolicies")
	}
}

func TestKindEnvClusterRoleGrantsCiliumEnvoyConfigCacheAccess(t *testing.T) {
	if !clusterRoleAllows(t, "cilium.io", "ciliumenvoyconfigs", "get", "list", "watch") {
		t.Fatal("ClusterRole must grant get, list, and watch on cilium.io/ciliumenvoyconfigs")
	}
}

func clusterRoleAllows(t *testing.T, apiGroup, resource string, verbs ...string) bool {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("..", "..", "..", "install", "manifests", "kindenv", "clusterrole.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	var role rbacv1.ClusterRole
	if err := yaml.Unmarshal(data, &role); err != nil {
		t.Fatal(err)
	}

	for _, rule := range role.Rules {
		if !contains(rule.APIGroups, apiGroup) || !contains(rule.Resources, resource) {
			continue
		}
		for _, verb := range verbs {
			if !contains(rule.Verbs, verb) {
				return false
			}
		}
		return true
	}
	return false
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func TestKindEnvClusterRoleGrantsCiliumNetworkPolicyCacheAccess(t *testing.T) {
	for _, resource := range []string{"ciliumnetworkpolicies", "ciliumclusterwidenetworkpolicies"} {
		if !clusterRoleAllows(t, "cilium.io", resource, "get", "list", "watch") {
			t.Errorf("ClusterRole must grant get, list, and watch on cilium.io/%s", resource)
		}
	}
}

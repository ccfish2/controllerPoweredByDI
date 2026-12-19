package networkpolicy

import (
	"os"
	"path/filepath"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"
)

func TestKindEnvClusterRoleGrantsNetworkPolicyCacheAccess(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "install", "manifests", "kindenv", "clusterrole.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	var role rbacv1.ClusterRole
	if err := yaml.Unmarshal(data, &role); err != nil {
		t.Fatal(err)
	}

	for _, rule := range role.Rules {
		if !contains(rule.APIGroups, "networking.k8s.io") || !contains(rule.Resources, "networkpolicies") {
			continue
		}
		if contains(rule.Verbs, "get") && contains(rule.Verbs, "list") && contains(rule.Verbs, "watch") {
			return
		}
	}

	t.Fatal("ClusterRole must grant get, list, and watch on networking.k8s.io/networkpolicies")
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

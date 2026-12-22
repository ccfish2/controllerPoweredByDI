package networkpolicy

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ccfish2/controllerPoweredByDI/agent/nftables"
	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"
)

func loadClusterNetworkPolicyFixture(t *testing.T, name string) unstructured.Unstructured {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "anp", name))
	require.NoError(t, err)
	var object map[string]interface{}
	require.NoError(t, yaml.Unmarshal(data, &object))
	return unstructured.Unstructured{Object: object}
}

func TestTranslateClusterNetworkPolicyAdminIngressAndEgress(t *testing.T) {
	policy := loadClusterNetworkPolicyFixture(t, "cluster_wide_allow.yaml")
	namespaces := map[string]*corev1.Namespace{
		"monitoring-ns": {ObjectMeta: metav1.ObjectMeta{Name: "monitoring-ns", Labels: map[string]string{"kubernetes.io/metadata.name": "monitoring-ns"}}},
		"kube-system":   {ObjectMeta: metav1.ObjectMeta{Name: "kube-system", Labels: map[string]string{"kubernetes.io/metadata.name": "kube-system"}}},
		"app-ns":        {ObjectMeta: metav1.ObjectMeta{Name: "app-ns", Labels: map[string]string{"kubernetes.io/metadata.name": "app-ns"}}},
	}
	podsByNamespace := map[string][]*corev1.Pod{
		"monitoring-ns": {{ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring-ns", Name: "prom", Labels: map[string]string{"app": "prom"}}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{PodIP: "10.244.1.10"}}},
		"kube-system":   {{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "dns", Labels: map[string]string{"app": "kube-dns"}}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{PodIP: "10.244.1.53"}}},
		"app-ns":        {{ObjectMeta: metav1.ObjectMeta{Namespace: "app-ns", Name: "app", Labels: map[string]string{"app": "web"}}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{PodIP: "10.244.1.20"}}},
	}
	byNode := map[string]map[string]*sharednp.Policy{"node-a": {}}
	require.NoError(t, translateClusterNetworkPolicies([]unstructured.Unstructured{policy}, podsByNamespace, namespaces, byNode))
	translated := byNode["node-a"]["cnp/cluster-wide-allow-example"]
	require.NotNil(t, translated)
	require.Equal(t, "Admin", translated.Source)
	require.Equal(t, int32(30), translated.Priority)
	require.Len(t, translated.AdminIngress, 1)
	require.Equal(t, "Accept", translated.AdminIngress[0].Action)
	require.Equal(t, []string{"10.244.1.10"}, translated.AdminIngress[0].Peers)
	require.Len(t, translated.AdminEgress, 1)
	require.Equal(t, "Accept", translated.AdminEgress[0].Action)
	require.Equal(t, []string{"10.244.1.53"}, translated.AdminEgress[0].Peers)
}

func TestTranslateClusterNetworkPolicyResolvesNamedPort(t *testing.T) {
	policy := loadClusterNetworkPolicyFixture(t, "delegate_to_existing_np.yaml")
	namespaces := map[string]*corev1.Namespace{"bar-ns-1": {ObjectMeta: metav1.ObjectMeta{Name: "bar-ns-1", Labels: map[string]string{"kubernetes.io/metadata.name": "bar-ns-1"}}}}
	pods := map[string][]*corev1.Pod{"bar-ns-1": {{
		ObjectMeta: metav1.ObjectMeta{Namespace: "bar-ns-1", Name: "service", Labels: map[string]string{"app": "svc-pub"}},
		Spec:       corev1.PodSpec{NodeName: "node-a", Containers: []corev1.Container{{Name: "service", Ports: []corev1.ContainerPort{{Name: "web-alt", ContainerPort: 8443, Protocol: corev1.ProtocolTCP}}}}},
		Status:     corev1.PodStatus{PodIP: "10.244.2.10"},
	}}}
	byNode := map[string]map[string]*sharednp.Policy{"node-a": {}}
	require.NoError(t, translateClusterNetworkPolicies([]unstructured.Unstructured{policy}, pods, namespaces, byNode))
	translated := byNode["node-a"]["cnp/pub-svc-delegate-example"]
	require.NotNil(t, translated)
	require.Len(t, translated.AdminEgress, 1)
	rule := translated.AdminEgress[0]
	require.Equal(t, "Pass", rule.Action)
	require.True(t, rule.HasNamedPorts)
	require.Contains(t, rule.PeerPorts["10.244.2.10"], sharednp.CompiledPort{Protocol: "TCP", Port: 8443})
	require.Contains(t, rule.Ports, sharednp.CompiledPort{Protocol: "TCP", Port: 8080})
	require.Contains(t, rule.Ports, sharednp.CompiledPort{Protocol: "UDP", Port: 53})
}

func TestTranslateClusterNetworkPolicyBaselineTier(t *testing.T) {
	policy := loadClusterNetworkPolicyFixture(t, "cluster_wide_trigger.yaml")
	namespaces := map[string]*corev1.Namespace{"apps": {ObjectMeta: metav1.ObjectMeta{Name: "apps"}}}
	pods := map[string][]*corev1.Pod{"apps": {{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "api"}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{PodIP: "10.244.3.10"}}}}
	byNode := map[string]map[string]*sharednp.Policy{"node-a": {}}
	require.NoError(t, translateClusterNetworkPolicies([]unstructured.Unstructured{policy}, pods, namespaces, byNode))
	translated := byNode["node-a"]["cnp/default"]
	require.NotNil(t, translated)
	require.Equal(t, "Baseline", translated.Source)
	require.Equal(t, "Deny", translated.AdminIngress[0].Action)
	require.Len(t, translated.SelectedPods, 1)
}

func TestTranslateTenantStoryFailsClosedForUnimplementedPeer(t *testing.T) {
	policy := loadClusterNetworkPolicyFixture(t, "tenant_isolate.yaml")
	namespaces := map[string]*corev1.Namespace{
		"tenant-a": {ObjectMeta: metav1.ObjectMeta{Name: "tenant-a", Labels: map[string]string{"tenant": "a"}}},
		"other":    {ObjectMeta: metav1.ObjectMeta{Name: "other"}},
	}
	pods := map[string][]*corev1.Pod{
		"tenant-a": {{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-a", Name: "api"}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{PodIP: "10.244.4.10"}}},
		"other":    {{ObjectMeta: metav1.ObjectMeta{Namespace: "other", Name: "client"}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{PodIP: "10.244.5.10"}}},
	}
	byNode := map[string]map[string]*sharednp.Policy{"node-a": {}}
	require.NoError(t, translateClusterNetworkPolicies([]unstructured.Unstructured{policy}, pods, namespaces, byNode))
	translated := byNode["node-a"]["cnp/tenant-creation-example"]
	require.NotNil(t, translated)
	require.Len(t, translated.AdminIngress, 2)
	require.Equal(t, "Deny", translated.AdminIngress[0].Action)
	require.True(t, translated.AdminIngress[0].AllPeers)
}

func TestTranslateClusterNetworkPolicyAdminDeny(t *testing.T) {
	policy := loadClusterNetworkPolicyFixture(t, "cluster_wide_deny.yaml")
	namespaces := map[string]*corev1.Namespace{
		"sensitive-ns": {ObjectMeta: metav1.ObjectMeta{Name: "sensitive-ns", Labels: map[string]string{"kubernetes.io/metadata.name": "sensitive-ns"}}},
		"client-ns":    {ObjectMeta: metav1.ObjectMeta{Name: "client-ns"}},
	}
	pods := map[string][]*corev1.Pod{
		"sensitive-ns": {{ObjectMeta: metav1.ObjectMeta{Namespace: "sensitive-ns", Name: "db"}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{PodIP: "10.244.6.10"}}},
		"client-ns":    {{ObjectMeta: metav1.ObjectMeta{Namespace: "client-ns", Name: "client"}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{PodIP: "10.244.7.10"}}},
	}
	byNode := map[string]map[string]*sharednp.Policy{"node-a": {}}
	require.NoError(t, translateClusterNetworkPolicies([]unstructured.Unstructured{policy}, pods, namespaces, byNode))
	translated := byNode["node-a"]["cnp/cluster-wide-deny-example"]
	require.NotNil(t, translated)
	require.Equal(t, "Admin", translated.Source)
	require.Equal(t, int32(10), translated.Priority)
	require.Equal(t, "Deny", translated.AdminIngress[0].Action)
	require.Equal(t, []string{"10.244.6.10", "10.244.7.10"}, translated.AdminIngress[0].Peers)
}

func TestReconcilePublishesClusterNetworkPolicyToNodeSnapshot(t *testing.T) {
	scheme := runtime.NewScheme()
	addClusterNetworkPolicyToScheme(scheme)
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, networkingv1.AddToScheme(scheme))

	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "apps"}}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "api", Labels: map[string]string{"app": "api"}},
		Spec:       corev1.PodSpec{NodeName: "node-a"},
		Status:     corev1.PodStatus{PodIP: "10.244.8.10"},
	}
	cnp := clusterNetworkPolicyObject()
	cnp.SetName("admin-deny-all")
	cnp.Object["spec"] = map[string]interface{}{
		"tier": "Admin", "priority": int64(5),
		"subject": map[string]interface{}{"namespaces": map[string]interface{}{}},
		"ingress": []interface{}{map[string]interface{}{
			"action": "Deny",
			"from":   []interface{}{map[string]interface{}{"namespaces": map[string]interface{}{}}},
		}},
	}
	apiClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(namespace, node, pod, cnp).Build()
	publisher := &recordingPublisher{configs: make(chan sharednp.NodePolicyConfig, 1)}
	reconciler := &Reconciler{Client: apiClient, Publisher: publisher}

	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKey{Name: cnp.GetName()}})
	require.NoError(t, err)
	config := <-publisher.configs
	require.Equal(t, "node-a", config.NodeName)
	require.Len(t, config.Policies, 1)
	require.Equal(t, "Admin", config.Policies[0].Source)
	require.Equal(t, "admin-deny-all", config.Policies[0].Name)

	script, err := nftables.Compile(config)
	require.NoError(t, err)
	require.Contains(t, script, "admin ip saddr 10.244.8.10 ip daddr 10.244.8.10 drop")
}

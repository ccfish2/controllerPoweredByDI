package networkpolicy

import (
	"context"
	"os"
	"testing"
	"time"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

type recordingPublisher struct {
	configs chan sharednp.NodePolicyConfig
	hub     *StreamHub
}

func (p *recordingPublisher) Publish(ctx context.Context, cfg sharednp.NodePolicyConfig) error {
	if p.hub != nil {
		if err := p.hub.Publish(ctx, cfg); err != nil {
			return err
		}
	}
	select {
	case p.configs <- cfg:
	default:
	}
	return nil
}

// This is an API-server-backed integration test: the manager watches real
// NetworkPolicy/Pod events, the reconciler compiles the node snapshot, and the
// publisher output is round-tripped through the controller/agent wire codec.
func TestNetworkPolicyToNodeConfigEnvtest(t *testing.T) {
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Skip("set KUBEBUILDER_ASSETS to run envtest (kube-apiserver and etcd binaries)")
	}
	testEnv := &envtest.Environment{BinaryAssetsDirectory: assets}
	cfg, err := testEnv.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, testEnv.Stop()) })

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, networkingv1.AddToScheme(scheme))
	apiClient, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)
	publisher := &recordingPublisher{configs: make(chan sharednp.NodePolicyConfig, 16), hub: NewStreamHub()}
	reconciler := &Reconciler{Client: mgr.GetClient(), Publisher: publisher}
	require.NoError(t, reconciler.SetupWithManager(mgr))

	managerCtx, stopManager := context.WithCancel(ctx)
	managerErr := make(chan error, 1)
	go func() { managerErr <- mgr.Start(managerCtx) }()
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx), "manager cache did not sync")
	t.Cleanup(func() {
		stopManager()
		select {
		case err := <-managerErr:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("controller-runtime manager did not stop")
		}
	})

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "policy-test"}}
	require.NoError(t, apiClient.Create(ctx, ns))
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-a"}}
	require.NoError(t, apiClient.Create(ctx, node))
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: ns.Name, Name: "client", Labels: map[string]string{"app": "client"},
	}, Spec: corev1.PodSpec{NodeName: "worker-a", Containers: []corev1.Container{{Name: "pause", Image: "registry.k8s.io/pause:3.10"}}}}
	require.NoError(t, apiClient.Create(ctx, pod))
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns.Name, Name: "isolate-client"},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "client"}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		},
	}
	require.NoError(t, apiClient.Create(ctx, policy))

	var got sharednp.NodePolicyConfig
	for {
		select {
		case candidate := <-publisher.configs:
			if candidate.NodeName == "worker-a" && len(candidate.Policies) == 1 && candidate.Policies[0].Name == policy.Name {
				got = candidate
				goto received
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for compiled NetworkPolicy snapshot: %v", ctx.Err())
		}
	}
received:
	require.Equal(t, "worker-a", got.NodeName)
	require.NotEmpty(t, got.Revision)
	require.Len(t, got.Policies, 1)
	require.Equal(t, policy.Name, got.Policies[0].Name)
	require.Equal(t, map[string]string{"app": "client"}, got.Policies[0].PodSelector.MatchLabels)
	require.Len(t, got.Policies[0].SelectedPods, 1)
	require.Equal(t, "client", got.Policies[0].SelectedPods[0].Name)

	publisher.hub.mu.RLock()
	wire := publisher.hub.latest["worker-a"]
	publisher.hub.mu.RUnlock()
	require.NotNil(t, wire, "controller publisher did not retain node snapshot")
	decoded, err := sharednp.DecodeConfig(wire)
	require.NoError(t, err)
	require.Equal(t, got, decoded)
}

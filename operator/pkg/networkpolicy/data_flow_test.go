package networkpolicy

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/ccfish2/controllerPoweredByDI/agent/nftables"
	"github.com/ccfish2/controllerPoweredByDI/agent/nodeagent"
	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type dataFlowProxy struct{ events chan string }

func (p dataFlowProxy) Prepare(context.Context, sharednp.NodePolicyConfig) error {
	p.events <- "proxy-prepare"
	return nil
}

func (p dataFlowProxy) Commit(context.Context, sharednp.NodePolicyConfig) error {
	p.events <- "proxy-commit"
	return nil
}

type dataFlowNFTables struct {
	events  chan string
	scripts chan string
}

func (n dataFlowNFTables) Apply(_ context.Context, config sharednp.NodePolicyConfig) error {
	script, err := nftables.Compile(config)
	if err != nil {
		return err
	}
	n.events <- "nftables-apply"
	n.scripts <- script
	return nil
}

func TestNetworkPolicyControllerToAgentDataFlow(t *testing.T) {
	tests := []struct {
		name       string
		ingress    []networkingv1.NetworkPolicyIngressRule
		wantDrop   bool
		policyName string
	}{
		{
			name:       "allow all ingress",
			ingress:    []networkingv1.NetworkPolicyIngressRule{{}},
			policyName: "allow-all-ingress",
		},
		{
			name:       "deny all ingress",
			policyName: "deny-all-ingress",
			wantDrop:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)

			scheme := runtime.NewScheme()
			addClusterNetworkPolicyToScheme(scheme)
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, networkingv1.AddToScheme(scheme))

			namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "np-agent-dev"}}
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-a"}}
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace.Name, Name: "nginx"},
				Spec:       corev1.PodSpec{NodeName: node.Name},
				Status:     corev1.PodStatus{PodIP: "10.244.1.10"},
			}
			policy := &networkingv1.NetworkPolicy{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace.Name, Name: tt.policyName},
				Spec: networkingv1.NetworkPolicySpec{
					PodSelector: metav1.LabelSelector{},
					Ingress:     tt.ingress,
					PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				},
			}
			apiClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(namespace, node, pod, policy).
				Build()

			hub := NewStreamHub()
			reconciler := &Reconciler{Client: apiClient, Publisher: hub}
			_, err := reconciler.Reconcile(ctx, ctrl.Request{})
			require.NoError(t, err)

			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			server := grpc.NewServer()
			sharednp.RegisterNodeAgentControlServer(server, &ControlServer{Hub: hub})
			go func() { _ = server.Serve(listener) }()
			t.Cleanup(server.Stop)

			events := make(chan string, 3)
			scripts := make(chan string, 1)
			agent, err := nodeagent.New("worker-a", dataFlowProxy{events: events}, dataFlowNFTables{
				events: events, scripts: scripts,
			})
			require.NoError(t, err)
			streamClient := &nodeagent.StreamClient{
				Address:      listener.Addr().String(),
				NodeName:     "worker-a",
				Agent:        agent,
				MinReconnect: 10 * time.Millisecond,
				MaxReconnect: 20 * time.Millisecond,
			}
			streamDone := make(chan error, 1)
			go func() { streamDone <- streamClient.Run(ctx) }()
			t.Cleanup(func() {
				cancel()
				select {
				case err := <-streamDone:
					require.ErrorIs(t, err, context.Canceled)
				case <-time.After(3 * time.Second):
					t.Error("node-agent stream did not stop after cancellation")
				}
			})

			hub.mu.RLock()
			wire := hub.latest[node.Name]
			hub.mu.RUnlock()
			require.NotNil(t, wire)
			config, err := sharednp.DecodeConfig(wire)
			require.NoError(t, err)
			require.Equal(t, tt.policyName, config.Policies[0].Name)
			require.Len(t, config.Policies[0].SelectedPods, 1)
			require.Equal(t, pod.Name, config.Policies[0].SelectedPods[0].Name)

			require.Eventually(t, func() bool {
				status, ok := hub.StatusForNode(node.Name)
				return ok && status.Applied && status.InSync &&
					status.AppliedRevision == config.Revision && status.Connected
			}, 3*time.Second, 10*time.Millisecond)
			require.Equal(t, []string{"proxy-prepare", "nftables-apply", "proxy-commit"}, []string{
				<-events, <-events, <-events,
			})

			script := <-scripts
			if tt.wantDrop {
				require.Contains(t, script, "ip daddr 10.244.1.10 drop")
			} else {
				require.NotContains(t, script, " drop")
			}
		})
	}
}

package networkpolicy

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	hivecell "github.com/ccfish2/infra/pkg/hive/cell"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/event"
	metricserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type testLogWriter struct{ lines *[]string }

func (w *testLogWriter) Write(p []byte) (int, error) {
	*w.lines = append(*w.lines, strings.TrimSpace(string(p)))
	return len(p), nil
}

type recordingPublisher struct {
	configs chan sharednp.NodePolicyConfig
	hub     *StreamHub
}

type failingPublisher struct {
	err error
}

func (p failingPublisher) Publish(context.Context, sharednp.NodePolicyConfig) error {
	return p.err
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

func TestReconcileLogsNetworkPolicyMetadata(t *testing.T) {
	scheme := runtime.NewScheme()
	addClusterNetworkPolicyToScheme(scheme)
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, networkingv1.AddToScheme(scheme))

	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "policy-debug-test"}}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-debug"}}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace.Name,
			Name:      "selected",
			Labels:    map[string]string{"app": "selected"},
		},
		Spec: corev1.PodSpec{NodeName: node.Name},
	}
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:       namespace.Name,
			Name:            "debug-policy",
			Generation:      7,
			ResourceVersion: "rv-7",
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "selected"}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		},
	}
	apiClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(namespace, node, pod, policy).Build()

	var logLines []string
	logger := slog.New(slog.NewTextHandler(&testLogWriter{lines: &logLines}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	reconciler := &Reconciler{
		Client:    apiClient,
		Publisher: &recordingPublisher{configs: make(chan sharednp.NodePolicyConfig, 1)},
		Logger:    logger,
	}

	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(policy)})
	require.NoError(t, err)

	logOutput := strings.Join(logLines, "\n")
	require.Contains(t, logOutput, "NetworkPolicy reconcile started")
	require.Contains(t, logOutput, "NetworkPolicy reconcile worker entered")
	require.Contains(t, logOutput, "NetworkPolicy reconcile fetched snapshot")
	require.Contains(t, logOutput, "NetworkPolicy observed in cache")
	require.Contains(t, logOutput, "NetworkPolicy reconcile step started")
	require.Contains(t, logOutput, "NetworkPolicy selector normalization started")
	require.Contains(t, logOutput, "NetworkPolicy selector normalization completed")
	require.Contains(t, logOutput, "NetworkPolicy policy translation started")
	require.Contains(t, logOutput, "NetworkPolicy policy translation completed")
	require.Contains(t, logOutput, "NetworkPolicy node configuration build started")
	require.Contains(t, logOutput, "NetworkPolicy node configuration built")
	require.Contains(t, logOutput, "NetworkPolicy node configuration publish started")
	require.Contains(t, logOutput, "NetworkPolicy node configuration publish returned")
	require.Contains(t, logOutput, "NetworkPolicy reconcile finished")
	require.Contains(t, logOutput, namespace.Name)
	require.Contains(t, logOutput, policy.Name)
	require.Contains(t, logOutput, "generation")
	require.Contains(t, logOutput, "7")
	require.Contains(t, logOutput, "resourceVersion")
	require.Contains(t, logOutput, "rv-7")
	require.Contains(t, logOutput, "success")
}

func TestReconcileLogsNodePublishFailure(t *testing.T) {
	scheme := runtime.NewScheme()
	addClusterNetworkPolicyToScheme(scheme)
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, networkingv1.AddToScheme(scheme))

	policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{
		Namespace: "policy-debug-test", Name: "publish-failure", Generation: 3, ResourceVersion: "rv-3",
	}}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-debug"}}
	apiClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(policy, node).Build()
	publishErr := errors.New("publish unavailable")

	var logLines []string
	logger := slog.New(slog.NewTextHandler(&testLogWriter{lines: &logLines}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	reconciler := &Reconciler{Client: apiClient, Publisher: failingPublisher{err: publishErr}, Logger: logger}

	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(policy)})
	require.ErrorIs(t, err, publishErr)

	logOutput := strings.Join(logLines, "\n")
	require.Contains(t, logOutput, "NetworkPolicy node configuration publish started")
	require.Contains(t, logOutput, "NetworkPolicy node configuration publish failed")
	require.Contains(t, logOutput, "NetworkPolicy reconciliation failed")
	require.Contains(t, logOutput, "publish_node_config")
	require.Contains(t, logOutput, "rv-3")
}

func TestNetworkPolicyWatchPredicateAcceptsEveryEvent(t *testing.T) {
	var logLines []string
	logger := slog.New(slog.NewTextHandler(&testLogWriter{lines: &logLines}, &slog.HandlerOptions{Level: slog.LevelDebug}))

	predicate := networkPolicyEventPredicate(logger.With("controller", "networkpolicy"))
	oldPolicy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{
		Namespace: "policy-test", Name: "allow-test", ResourceVersion: "1",
	}}
	newPolicy := oldPolicy.DeepCopy()
	newPolicy.ResourceVersion = "2"

	require.True(t, predicate.Create(event.CreateEvent{Object: newPolicy}))
	require.True(t, predicate.Update(event.UpdateEvent{ObjectOld: oldPolicy, ObjectNew: newPolicy}))
	require.True(t, predicate.Delete(event.DeleteEvent{Object: newPolicy}))
	require.True(t, predicate.Generic(event.GenericEvent{Object: newPolicy}))

	logOutput := strings.Join(logLines, "\n")
	require.Contains(t, logOutput, `event=create`)
	require.Contains(t, logOutput, `event=update`)
	require.Contains(t, logOutput, `event=delete`)
	require.Contains(t, logOutput, `event=generic`)
	require.Contains(t, logOutput, `decision=accept`)
	require.Contains(t, logOutput, `requestNamespace=policy-test`)
	require.Contains(t, logOutput, `requestName=allow-test`)
	require.Contains(t, logOutput, "policy-test")
	require.Contains(t, logOutput, "allow-test")
}

func TestRequestsForPodEventMapsNamespacePolicies(t *testing.T) {
	scheme := runtime.NewScheme()
	addClusterNetworkPolicyToScheme(scheme)
	require.NoError(t, networkingv1.AddToScheme(scheme))
	policyInNamespace := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{
		Namespace: "policy-test", Name: "allow-test",
	}}
	policyElsewhere := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{
		Namespace: "other", Name: "deny-test",
	}}
	apiClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(policyInNamespace, policyElsewhere).Build()
	reconciler := &Reconciler{Client: apiClient}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: "policy-test", Name: "selected",
	}}

	requests := reconciler.requestsForPodEvent(context.Background(), pod)
	require.Equal(t, []reconcile.Request{{
		NamespacedName: client.ObjectKey{Namespace: "policy-test", Name: "allow-test"},
	}}, requests)
}

func TestRequestsForPodEventLogsNetworkPolicyListErrors(t *testing.T) {
	scheme := runtime.NewScheme()
	addClusterNetworkPolicyToScheme(scheme)
	require.NoError(t, networkingv1.AddToScheme(scheme))
	baseClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	listErr := errors.New("list forbidden")
	reconciler := &Reconciler{Client: networkPolicyListErrorClient{Client: baseClient, err: listErr}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: "policy-test", Name: "selected",
	}}

	var logLines []string
	logger := slog.New(slog.NewTextHandler(&testLogWriter{lines: &logLines}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	reconciler.Logger = logger

	require.Empty(t, reconciler.requestsForPodEvent(context.Background(), pod))
	logOutput := strings.Join(logLines, "\n")
	require.Contains(t, logOutput, "Failed to list NetworkPolicies for Pod event")
	require.Contains(t, logOutput, "list forbidden")
}

type networkPolicyListErrorClient struct {
	client.Client
	err error
}

func (c networkPolicyListErrorClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*networkingv1.NetworkPolicyList); ok {
		return c.err
	}
	return c.Client.List(ctx, list, opts...)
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

	registrationLogOutput := captureConfiguredNetworkPolicyLogger(t)
	testLogger := captureControllerRuntimeLogs(t, func(string) {})
	registrationOutput := func() string { return registrationLogOutput.String() }

	scheme := runtime.NewScheme()
	addClusterNetworkPolicyToScheme(scheme)
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, networkingv1.AddToScheme(scheme))
	apiClient, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 scheme,
		Logger:                 testLogger,
		Metrics:                metricserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)
	publisher := &recordingPublisher{configs: make(chan sharednp.NodePolicyConfig, 16), hub: NewStreamHub()}
	require.NoError(t, register(params{
		Lifecycle: hivecell.NewDefaultLifecycle(nil, 0, 0),
		Manager:   mgr,
		Publisher: publisher,
		Hub:       publisher.hub,
		Config:    Config{Enabled: true, GRPCAddress: "127.0.0.1:0"},
	}))
	registrationOutputBeforeStart := registrationOutput()
	require.Contains(t, registrationOutputBeforeStart, "NetworkPolicy SetupWithManager started")
	require.Contains(t, registrationOutputBeforeStart, "NetworkPolicy watch registered")
	require.Contains(t, registrationOutputBeforeStart, "NetworkPolicy SetupWithManager finished")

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
	require.Eventually(t, func() bool {
		output := registrationOutput()
		return strings.Contains(output, "NetworkPolicy source event received and accepted for reconcile enqueue") &&
			strings.Contains(output, "NetworkPolicy reconcile finished")
	}, 5*time.Second, 20*time.Millisecond, "NetworkPolicy watch and reconcile logs were not observed")
	require.Equal(t, "worker-a", got.NodeName)
	require.NotEmpty(t, got.Revision)
	require.Len(t, got.Policies, 1)
	require.Equal(t, policy.Name, got.Policies[0].Name)
	require.Equal(t, int64(1), got.Policies[0].Generation)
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

	eventOutput := registrationOutput()
	require.Contains(t, eventOutput, "NetworkPolicy SetupWithManager started")
	require.Contains(t, eventOutput, "NetworkPolicy SetupWithManager finished")
	require.Contains(t, eventOutput, "NetworkPolicy watch registered")
	require.Contains(t, eventOutput, networkingv1.SchemeGroupVersion.String())
	require.Contains(t, eventOutput, "NetworkPolicy source event received and accepted for reconcile enqueue")
	require.Contains(t, eventOutput, "NetworkPolicy source handler received event")
	require.Contains(t, eventOutput, "NetworkPolicy reconcile request queue add starting")
	require.Contains(t, eventOutput, "NetworkPolicy reconcile request queue add returned")
	require.Contains(t, eventOutput, policy.Namespace)
	require.Contains(t, eventOutput, policy.Name)
	require.Contains(t, eventOutput, "NetworkPolicy reconcile request dequeued")
	require.Contains(t, eventOutput, "NetworkPolicy reconcile started")
	require.Contains(t, eventOutput, "NetworkPolicy reconcile worker entered")
	require.Contains(t, eventOutput, "NetworkPolicy reconcile fetched snapshot")
	require.Contains(t, eventOutput, "NetworkPolicy selector normalization completed")
	require.Contains(t, eventOutput, "NetworkPolicy policy translation completed")
	require.Contains(t, eventOutput, "NetworkPolicy node configuration built")
	require.Contains(t, eventOutput, "NetworkPolicy node configuration publish returned")
	require.Contains(t, eventOutput, "NetworkPolicy reconcile finished")
}

func TestCompileIngressRulesResolvesNamespaceSelectorAndPort(t *testing.T) {
	port := intstr.FromInt32(80)
	policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "dest"}}
	policy.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{
		From:  []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"team": "test"}}}},
		Ports: []networkingv1.NetworkPolicyPort{{Port: &port}},
	}}
	pods := map[string][]*corev1.Pod{"source": {
		{ObjectMeta: metav1.ObjectMeta{Namespace: "source", Labels: map[string]string{"app": "client"}}, Status: corev1.PodStatus{PodIP: "10.244.2.7"}},
	}}
	namespaces := map[string]*corev1.Namespace{"source": {
		ObjectMeta: metav1.ObjectMeta{Name: "source", Labels: map[string]string{"team": "test"}},
	}}
	got, err := compileIngressRules(policy, pods, namespaces)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, []string{"10.244.2.7"}, got[0].FromIPs)
	require.False(t, got[0].FromAll)
	require.Equal(t, []sharednp.CompiledPort{{Protocol: "TCP", Port: 80}}, got[0].Ports)
}

func TestCompileIngressRulesRejectsIPBlock(t *testing.T) {
	policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "dest"}}
	policy.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{
		From: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "10.0.0.0/8"}}},
	}}
	_, err := compileIngressRules(policy, nil, nil)
	require.ErrorContains(t, err, "ipBlock is not supported")
}

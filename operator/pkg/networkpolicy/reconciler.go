package networkpolicy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"time"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type Reconciler struct {
	Client    client.Client
	Publisher NodeConfigPublisher
	Logger    *slog.Logger
}

// Reconcile currently rebuilds complete snapshots from the API cache. This is
// deliberately simple and correct for the first vertical slice, but costs
// O(policies + pods + nodes) per event. Before large-cluster rollout, replace
// this with indexed per-namespace/per-node compilation and a coalescing workqueue.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (result ctrl.Result, reconcileErr error) {
	logger := r.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger = logger.With(
		"controller", "networkpolicy",
		"requestNamespace", req.Namespace,
		"requestName", req.Name,
	)
	reconcileStarted := time.Now()
	phase := "entry"
	logger.Info("NetworkPolicy reconcile entered")
	logger.Info("NetworkPolicy reconcile started",
		"requestNamespace", req.Namespace,
		"requestName", req.Name,
	)
	logger.Info("NetworkPolicy reconcile worker entered")
	logger.Info("NetworkPolicy reconcile request dequeued",
		"namespace", req.Namespace,
		"name", req.Name,
	)

	policyCount, nodeCount := 0, 0
	outcome := "error"
	triggerFound := false
	defer func() {
		if reconcileErr != nil {
			logger.Error("NetworkPolicy reconciliation failed", "error", reconcileErr,
				"phase", phase,
				"duration", time.Since(reconcileStarted),
				"outcome", "error",
			)
		}
		logger.Info("NetworkPolicy reconcile finished",
			"phase", phase,
			"duration", time.Since(reconcileStarted),
			"outcome", outcome,
			"policy_count", policyCount,
			"node_count", nodeCount,
			"requeue", result.Requeue,
			"requeueAfter", result.RequeueAfter,
		)
	}()

	phase = "list_network_policies"
	stepStarted := time.Now()
	logger.Info("NetworkPolicy reconcile step started", "step", phase)
	var policies networkingv1.NetworkPolicyList
	if err := r.Client.List(ctx, &policies); err != nil {
		logger.Error("NetworkPolicy reconcile step failed", "error", err,
			"step", phase,
			"duration", time.Since(stepStarted),
		)
		return ctrl.Result{}, fmt.Errorf("list NetworkPolicies: %w", err)
	}
	policyCount = len(policies.Items)

	clusterPolicyList := clusterNetworkPolicyList()
	if err := r.Client.List(ctx, clusterPolicyList); err != nil {
		return ctrl.Result{}, fmt.Errorf("list ClusterNetworkPolicies (%s): %w", clusterNetworkPolicyAPIVersion, err)
	}
	logger.Info("ClusterNetworkPolicy snapshot fetched", "apiVersion", clusterNetworkPolicyAPIVersion, "policy_count", len(clusterPolicyList.Items))

	for i := range policies.Items {
		policy := &policies.Items[i]
		if policy.Namespace == req.Namespace && policy.Name == req.Name && req.Name != "" {
			triggerFound = true
			logger = logger.With(
				"generation", policy.Generation,
				"resourceVersion", policy.ResourceVersion,
			)
			logger.Info("NetworkPolicy observed in cache",
				"generation", policy.Generation,
				"resourceVersion", policy.ResourceVersion,
			)
			break
		}
	}
	if req.Namespace == "" && req.Name != "" {
		for i := range clusterPolicyList.Items {
			policy := &clusterPolicyList.Items[i]
			if policy.GetName() == req.Name {
				triggerFound = true
				logger.Info("ClusterNetworkPolicy observed in cache",
					"name", policy.GetName(),
					"generation", policy.GetGeneration(),
					"resourceVersion", policy.GetResourceVersion(),
					"apiVersion", clusterNetworkPolicyAPIVersion,
				)
				break
			}
		}
	}
	logger.Info("NetworkPolicy reconcile step completed",
		"step", phase,
		"duration", time.Since(stepStarted),
		"policy_count", policyCount,
	)
	if req.Name != "" && !triggerFound {
		logger.Info("NetworkPolicy request no longer present in cache",
			"outcome", "deleted_or_stale",
		)
	}

	phase = "list_pods"
	stepStarted = time.Now()
	logger.Info("NetworkPolicy reconcile step started", "step", phase)
	var pods corev1.PodList
	if err := r.Client.List(ctx, &pods); err != nil {
		logger.Error("NetworkPolicy reconcile step failed", "error", err,
			"step", phase,
			"duration", time.Since(stepStarted),
		)
		return ctrl.Result{}, fmt.Errorf("list Pods: %w", err)
	}

	logger.Info("NetworkPolicy reconcile step completed",
		"step", phase,
		"duration", time.Since(stepStarted),
		"pod_count", len(pods.Items),
	)

	phase = "list_nodes"
	stepStarted = time.Now()
	logger.Info("NetworkPolicy reconcile step started", "step", phase)
	var namespaces corev1.NamespaceList
	if err := r.Client.List(ctx, &namespaces); err != nil {
		return ctrl.Result{}, fmt.Errorf("list Namespaces: %w", err)
	}
	namespaceByName := make(map[string]*corev1.Namespace, len(namespaces.Items))
	for i := range namespaces.Items {
		namespaceByName[namespaces.Items[i].Name] = &namespaces.Items[i]
	}
	var nodes corev1.NodeList
	if err := r.Client.List(ctx, &nodes); err != nil {
		logger.Error("NetworkPolicy reconcile step failed", "error", err,
			"step", phase,
			"duration", time.Since(stepStarted),
		)
		return ctrl.Result{}, fmt.Errorf("list Nodes: %w", err)
	}
	logger.Info("NetworkPolicy reconcile step completed",
		"step", phase,
		"duration", time.Since(stepStarted),
		"node_count", len(nodes.Items),
	)
	logger.Info("NetworkPolicy reconcile fetched snapshot",
		"policy_count", len(policies.Items),
		"pod_count", len(pods.Items),
		"node_count", len(nodes.Items),
	)

	phase = "index_pods_and_nodes"
	stepStarted = time.Now()
	logger.Info("NetworkPolicy reconcile step started", "step", phase)
	podsByNamespace := make(map[string][]*corev1.Pod)
	nodeSet := make(map[string]struct{}, len(nodes.Items))
	for i := range nodes.Items {
		nodeSet[nodes.Items[i].Name] = struct{}{}
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.Spec.NodeName != "" && pod.DeletionTimestamp == nil {
			podsByNamespace[pod.Namespace] = append(podsByNamespace[pod.Namespace], pod)
			nodeSet[pod.Spec.NodeName] = struct{}{}
		}
	}
	nodeNames := make([]string, 0, len(nodeSet))
	for node := range nodeSet {
		nodeNames = append(nodeNames, node)
	}
	sort.Strings(nodeNames)
	nodeCount = len(nodeNames)
	logger.Info("NetworkPolicy reconcile step completed",
		"step", phase,
		"duration", time.Since(stepStarted),
		"scheduled_pod_count", len(pods.Items),
		"node_count", nodeCount,
	)

	phase = "normalize_and_translate_policies"
	stepStarted = time.Now()
	logger.Info("NetworkPolicy policy normalization and translation started",
		"policy_count", len(policies.Items),
	)
	byNode := make(map[string]map[string]*sharednp.Policy, len(nodeNames))
	for _, node := range nodeNames {
		byNode[node] = make(map[string]*sharednp.Policy)
	}
	for i := range policies.Items {
		policy := &policies.Items[i]
		policyLogger := logger.With(
			"policy_namespace", policy.Namespace,
			"policy_name", policy.Name,
			"policy_generation", policy.Generation,
			"policy_resource_version", policy.ResourceVersion,
		)
		isTriggerPolicy := policy.Namespace == req.Namespace && policy.Name == req.Name
		logPolicyStep := func(message string, keyValues ...any) {
			if isTriggerPolicy {
				policyLogger.Info(message, keyValues...)
				return
			}
			policyLogger.Debug(message, keyValues...)
		}
		normalizeStarted := time.Now()
		logPolicyStep("NetworkPolicy selector normalization started")
		selector, err := metav1.LabelSelectorAsSelector(&policy.Spec.PodSelector)
		if err != nil {
			policyLogger.Error("NetworkPolicy selector normalization failed", "error", err,
				"duration", time.Since(normalizeStarted),
				"outcome", "error",
			)
			return ctrl.Result{}, fmt.Errorf("invalid selector for %s/%s: %w", policy.Namespace, policy.Name, err)
		}
		logPolicyStep("NetworkPolicy selector normalization completed",
			"duration", time.Since(normalizeStarted),
			"outcome", "success",
		)

		translateStarted := time.Now()
		logPolicyStep("NetworkPolicy policy translation started")
		if len(policy.Spec.PolicyTypes) == 0 && len(policy.Spec.Egress) > 0 {
			return ctrl.Result{}, fmt.Errorf("policy %s/%s has egress rules but egress enforcement is not implemented", policy.Namespace, policy.Name)
		}
		compiledIngress, compileErr := compileIngressRules(policy, podsByNamespace, namespaceByName)
		if compileErr != nil {
			return ctrl.Result{}, fmt.Errorf("compile ingress %s/%s: %w", policy.Namespace, policy.Name, compileErr)
		}
		selectedPodCount := 0
		selectedNodes := make(map[string]struct{})
		policyKey := policy.Namespace + "/" + policy.Name
		for _, pod := range podsByNamespace[policy.Namespace] {
			if pod.Spec.HostNetwork || !selector.Matches(labels.Set(pod.Labels)) {
				continue
			}
			nodePolicies := byNode[pod.Spec.NodeName]
			compiled := nodePolicies[policyKey]
			if compiled == nil {
				compiled = &sharednp.Policy{
					Source: "KubernetesNetworkPolicy", Namespace: policy.Namespace, Name: policy.Name, UID: string(policy.UID),
					Generation: policy.Generation, PodSelector: policy.Spec.PodSelector,
					PolicyTypes: policy.Spec.PolicyTypes, Ingress: policy.Spec.Ingress, Egress: policy.Spec.Egress,
					CompiledIngress: compiledIngress,
				}
				nodePolicies[policyKey] = compiled
			}
			podRef := sharednp.PodReference{Namespace: pod.Namespace, Name: pod.Name, UID: string(pod.UID),
				PodIP: pod.Status.PodIP}
			for _, podIP := range pod.Status.PodIPs {
				podRef.PodIPs = append(podRef.PodIPs, podIP.IP)
			}
			compiled.SelectedPods = append(compiled.SelectedPods, podRef)
			selectedPodCount++
			selectedNodes[pod.Spec.NodeName] = struct{}{}
		}
		logPolicyStep("NetworkPolicy policy translation completed",
			"duration", time.Since(translateStarted),
			"outcome", "success",
			"selected_pod_count", selectedPodCount,
			"selected_node_count", len(selectedNodes),
		)
	}
	if err := translateClusterNetworkPolicies(clusterPolicyList.Items, podsByNamespace, namespaceByName, byNode); err != nil {
		return ctrl.Result{}, fmt.Errorf("translate ClusterNetworkPolicies: %w", err)
	}
	logger.Info("ClusterNetworkPolicy translation completed", "policy_count", len(clusterPolicyList.Items))
	logger.Info("NetworkPolicy policy normalization and translation completed",
		"duration", time.Since(stepStarted),
		"policy_count", len(policies.Items),
		"cluster_policy_count", len(clusterPolicyList.Items),
		"outcome", "success",
	)

	phase = "publish_node_configs"
	publishAllStarted := time.Now()
	publishedNodeCount := 0
	for _, node := range nodeNames {
		phase = "build_node_config"
		nodeLogger := logger.With("node", node)
		buildStarted := time.Now()
		nodeLogger.Info("NetworkPolicy node configuration build started",
			"policy_count", len(byNode[node]),
		)
		nodePolicies := make([]sharednp.Policy, 0, len(byNode[node]))
		for _, policy := range byNode[node] {
			nodePolicies = append(nodePolicies, *policy)
		}
		sort.Slice(nodePolicies, func(i, j int) bool {
			if nodePolicies[i].Namespace != nodePolicies[j].Namespace {
				return nodePolicies[i].Namespace < nodePolicies[j].Namespace
			}
			return nodePolicies[i].Name < nodePolicies[j].Name
		})
		for i := range nodePolicies {
			sort.Slice(nodePolicies[i].SelectedPods, func(a, b int) bool {
				return nodePolicies[i].SelectedPods[a].Namespace+"/"+nodePolicies[i].SelectedPods[a].Name < nodePolicies[i].SelectedPods[b].Namespace+"/"+nodePolicies[i].SelectedPods[b].Name
			})
		}
		config := sharednp.NodePolicyConfig{APIVersion: sharednp.ProtocolVersion,
			Kind: sharednp.MessageTypeNodePolicyConfig, NodeName: node, Policies: nodePolicies}
		canonical, err := json.Marshal(config.Policies)
		if err != nil {
			nodeLogger.Error("NetworkPolicy node configuration build failed", "error", err,
				"phase", phase,
				"duration", time.Since(buildStarted),
				"outcome", "error",
			)
			return ctrl.Result{}, fmt.Errorf("hash node %s policy snapshot: %w", node, err)
		}
		digest := sha256.Sum256(canonical)
		config.Revision = hex.EncodeToString(digest[:])
		nodeLogger.Info("NetworkPolicy node configuration built",
			"duration", time.Since(buildStarted),
			"policy_count", len(config.Policies),
			"revision", config.Revision,
		)

		phase = "publish_node_config"
		publishStarted := time.Now()
		nodeLogger.Info("NetworkPolicy node configuration publish started",
			"revision", config.Revision,
			"policy_count", len(config.Policies),
		)
		if err := r.Publisher.Publish(ctx, config); err != nil {
			nodeLogger.Error("NetworkPolicy node configuration publish failed", "error", err,
				"duration", time.Since(publishStarted),
				"revision", config.Revision,
				"outcome", "error",
			)
			return ctrl.Result{}, fmt.Errorf("publish policy config for node %s: %w", node, err)
		}
		publishedNodeCount++
		nodeLogger.Info("NetworkPolicy node configuration publish returned",
			"duration", time.Since(publishStarted),
			"revision", config.Revision,
			"policy_count", len(config.Policies),
			"outcome", "success",
		)
	}
	logger.Info("NetworkPolicy node configuration publishing completed",
		"duration", time.Since(publishAllStarted),
		"published_node_count", publishedNodeCount,
		"outcome", "success",
	)
	phase = "complete"
	outcome = "success"
	return ctrl.Result{}, nil
}

func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	logger := r.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger = logger.With("controller", "networkpolicy")

	setupStarted := time.Now()
	setupOutcome := "error"
	logger.Info("NetworkPolicy SetupWithManager started",
		"primaryResource", "networkpolicies.networking.k8s.io",
		"additionalWatchKinds", []string{"v1/Pod", "v1/Namespace", clusterNetworkPolicyAPIVersion + "/ClusterNetworkPolicy"},
		"predicateDecision", "accept_all",
	)
	defer func() {
		logger.Info("NetworkPolicy SetupWithManager finished",
			"duration", time.Since(setupStarted),
			"outcome", setupOutcome,
		)
	}()

	if err := ctrl.NewControllerManagedBy(mgr).
		Named("networkpolicy").
		Watches(&networkingv1.NetworkPolicy{}, &networkPolicyQueueEventHandler{logger: logger},
			builder.WithPredicates(networkPolicyEventPredicate(logger))).
		Watches(clusterNetworkPolicyObject(), &networkPolicyQueueEventHandler{logger: logger.With("resource", "ClusterNetworkPolicy")},
			builder.WithPredicates(networkPolicyEventPredicate(logger.With("resource", "ClusterNetworkPolicy")))).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(
			func(ctx context.Context, obj client.Object) []reconcile.Request {
				return r.requestsForPodEvent(ctx, obj)
			})).
		Watches(&corev1.Namespace{}, handler.EnqueueRequestsFromMapFunc(
			func(ctx context.Context, obj client.Object) []reconcile.Request { return r.allPolicyRequests(ctx) })).
		Complete(r); err != nil {
		logger.Error("NetworkPolicy watch registration failed", "error", err)
		return fmt.Errorf("register NetworkPolicy watches: %w", err)
	}

	logger.Info("NetworkPolicy watch registered",
		"primaryResource", "networkpolicies.networking.k8s.io",
		"apiVersion", networkingv1.SchemeGroupVersion.String(),
		"kind", "NetworkPolicy",
		"additionalWatchKinds", []string{"v1/Pod", "v1/Namespace", clusterNetworkPolicyAPIVersion + "/ClusterNetworkPolicy"},
	)
	setupOutcome = "success"
	return nil
}

func networkPolicyEventPredicate(logger *slog.Logger) predicate.Predicate {
	logDecision := func(eventType string, obj client.Object) bool {
		if obj == nil {
			logger.Error("NetworkPolicy watch event received without an object",
				"eventType", eventType,
				"decision", "reject",
			)
			return false
		}

		logger.Info("NetworkPolicy source event received and accepted for reconcile enqueue",
			"event", eventType,
			"namespace", obj.GetNamespace(),
			"name", obj.GetName(),
			"generation", obj.GetGeneration(),
			"resourceVersion", obj.GetResourceVersion(),
			"requestNamespace", obj.GetNamespace(),
			"requestName", obj.GetName(),
			"decision", "accept",
		)
		return true
	}

	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return logDecision("create", e.Object)
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			obj := e.ObjectNew
			if obj == nil {
				obj = e.ObjectOld
			}
			return logDecision("update", obj)
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return logDecision("delete", e.Object)
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return logDecision("generic", e.Object)
		},
	}
}

type networkPolicyQueueEventHandler struct {
	logger *slog.Logger
}

func (h *networkPolicyQueueEventHandler) Create(
	ctx context.Context,
	e event.TypedCreateEvent[client.Object],
	q workqueue.TypedRateLimitingInterface[reconcile.Request],
) {
	h.enqueue(ctx, "create", e.Object, e.IsInInitialList, q)
}

func (h *networkPolicyQueueEventHandler) Update(
	ctx context.Context,
	e event.TypedUpdateEvent[client.Object],
	q workqueue.TypedRateLimitingInterface[reconcile.Request],
) {
	obj := e.ObjectNew
	if obj == nil {
		obj = e.ObjectOld
	}
	h.enqueue(ctx, "update", obj, false, q)
}

func (h *networkPolicyQueueEventHandler) Delete(
	ctx context.Context,
	e event.TypedDeleteEvent[client.Object],
	q workqueue.TypedRateLimitingInterface[reconcile.Request],
) {
	h.enqueue(ctx, "delete", e.Object, false, q)
}

func (h *networkPolicyQueueEventHandler) Generic(
	ctx context.Context,
	e event.TypedGenericEvent[client.Object],
	q workqueue.TypedRateLimitingInterface[reconcile.Request],
) {
	h.enqueue(ctx, "generic", e.Object, false, q)
}

func (h *networkPolicyQueueEventHandler) enqueue(
	ctx context.Context,
	eventType string,
	obj client.Object,
	isInitialList bool,
	q workqueue.TypedRateLimitingInterface[reconcile.Request],
) {
	if obj == nil {
		h.logger.Error("NetworkPolicy source handler received event without an object",
			"eventType", eventType,
		)
		return
	}

	logger := h.logger.With(
		"eventType", eventType,
		"namespace", obj.GetNamespace(),
		"name", obj.GetName(),
		"generation", obj.GetGeneration(),
		"resourceVersion", obj.GetResourceVersion(),
		"isInitialList", isInitialList,
	)
	logger.Info("NetworkPolicy source handler received event")

	request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(obj)}
	logger.Info("NetworkPolicy reconcile request queue add starting",
		"requestNamespace", request.Namespace,
		"requestName", request.Name,
		"queueLengthBeforeAdd", q.Len(),
		"queueShuttingDown", q.ShuttingDown(),
	)
	q.Add(request)
	logger.Info("NetworkPolicy reconcile request queue add returned",
		"requestNamespace", request.Namespace,
		"requestName", request.Name,
		"queueLengthAfterAdd", q.Len(),
		"queueShuttingDown", q.ShuttingDown(),
	)
}

func (r *Reconciler) requestsForPodEvent(ctx context.Context, obj client.Object) []reconcile.Request {
	// A source Pod can match a namespaceSelector in any policy namespace, so
	// enqueue all policies rather than only policies in the Pod's namespace.
	return r.allPolicyRequests(ctx)
}

// compileIngressRules resolves selector peers into source pod IPs. IPBlock and
// named ports are explicitly rejected until their semantics are implemented.
func compileIngressRules(policy *networkingv1.NetworkPolicy, podsByNamespace map[string][]*corev1.Pod, namespaces map[string]*corev1.Namespace) ([]sharednp.CompiledIngressRule, error) {
	out := make([]sharednp.CompiledIngressRule, 0, len(policy.Spec.Ingress))
	for ri, rule := range policy.Spec.Ingress {
		c := sharednp.CompiledIngressRule{FromAll: len(rule.From) == 0}
		if len(rule.From) > 0 {
			for pi, peer := range rule.From {
				if peer.IPBlock != nil {
					return nil, fmt.Errorf("ingress[%d].from[%d].ipBlock is not supported", ri, pi)
				}
				if peer.PodSelector == nil && peer.NamespaceSelector == nil {
					return nil, fmt.Errorf("ingress[%d].from[%d] has no selector", ri, pi)
				}
				podSel := labels.Everything()
				if peer.PodSelector != nil {
					sel, err := metav1.LabelSelectorAsSelector(peer.PodSelector)
					if err != nil {
						return nil, err
					}
					podSel = sel
				}
				nsNames := []string{policy.Namespace}
				if peer.NamespaceSelector != nil {
					nsSel, err := metav1.LabelSelectorAsSelector(peer.NamespaceSelector)
					if err != nil {
						return nil, err
					}
					nsNames = nsNames[:0]
					for name, ns := range namespaces {
						if nsSel.Matches(labels.Set(ns.Labels)) {
							nsNames = append(nsNames, name)
						}
					}
					sort.Strings(nsNames)
				}
				for _, ns := range nsNames {
					for _, pod := range podsByNamespace[ns] {
						if pod.Spec.HostNetwork || !podSel.Matches(labels.Set(pod.Labels)) {
							continue
						}
						for _, raw := range append([]string{pod.Status.PodIP}, podIPs(pod)...) {
							if ip := net.ParseIP(raw); ip != nil {
								c.FromIPs = append(c.FromIPs, ip.String())
							}
						}
					}
				}
			}
			sort.Strings(c.FromIPs)
			c.FromIPs = uniqueStrings(c.FromIPs)
		}
		for pi, p := range rule.Ports {
			proto := corev1.ProtocolTCP
			if p.Protocol != nil {
				proto = *p.Protocol
			}
			if proto != corev1.ProtocolTCP && proto != corev1.ProtocolUDP {
				return nil, fmt.Errorf("ingress[%d].ports[%d] protocol %q unsupported", ri, pi, proto)
			}
			if p.Port == nil {
				return nil, fmt.Errorf("ingress[%d].ports[%d] port is required", ri, pi)
			}
			if p.Port.Type != intstr.Int {
				return nil, fmt.Errorf("ingress[%d].ports[%d] named ports unsupported", ri, pi)
			}
			cp := sharednp.CompiledPort{Protocol: string(proto), Port: p.Port.IntVal}
			if p.EndPort != nil {
				cp.EndPort = *p.EndPort
			}
			if cp.Port < 1 || cp.Port > 65535 || (cp.EndPort != 0 && (cp.EndPort < cp.Port || cp.EndPort > 65535)) {
				return nil, fmt.Errorf("ingress[%d].ports[%d] invalid port range", ri, pi)
			}
			c.Ports = append(c.Ports, cp)
		}
		out = append(out, c)
	}
	return out, nil
}
func podIPs(p *corev1.Pod) []string {
	out := make([]string, 0, len(p.Status.PodIPs))
	for _, ip := range p.Status.PodIPs {
		out = append(out, ip.IP)
	}
	return out
}
func uniqueStrings(v []string) []string {
	if len(v) == 0 {
		return v
	}
	out := v[:1]
	for _, x := range v[1:] {
		if x != out[len(out)-1] {
			out = append(out, x)
		}
	}
	return out
}
func (r *Reconciler) allPolicyRequests(ctx context.Context) []reconcile.Request {
	var list networkingv1.NetworkPolicyList
	if r.Client.List(ctx, &list) != nil {
		return nil
	}
	out := make([]reconcile.Request, 0, len(list.Items)+4)
	for i := range list.Items {
		out = append(out, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	clusterPolicies := clusterNetworkPolicyList()
	if err := r.Client.List(ctx, clusterPolicies); err == nil {
		for i := range clusterPolicies.Items {
			out = append(out, reconcile.Request{NamespacedName: client.ObjectKey{Name: clusterPolicies.Items[i].GetName()}})
		}
	}
	if len(out) == 0 {
		out = append(out, reconcile.Request{NamespacedName: client.ObjectKey{Name: "__resync__"}})
	}
	return out
}

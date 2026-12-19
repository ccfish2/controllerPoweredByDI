package networkpolicy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrlLog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type Reconciler struct {
	Client    client.Client
	Publisher NodeConfigPublisher
}

// Reconcile currently rebuilds complete snapshots from the API cache. This is
// deliberately simple and correct for the first vertical slice, but costs
// O(policies + pods + nodes) per event. Before large-cluster rollout, replace
// this with indexed per-namespace/per-node compilation and a coalescing workqueue.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (result ctrl.Result, reconcileErr error) {
	logger := ctrlLog.FromContext(ctx)
	if req.Name != "" {
		logger = logger.WithValues("namespace", req.Namespace, "name", req.Name)
	}
	logger.V(1).Info("NetworkPolicy reconciliation started")

	policyCount, nodeCount := 0, 0
	defer func() {
		if reconcileErr != nil {
			logger.Error(reconcileErr, "NetworkPolicy reconciliation failed", "outcome", "error")
			return
		}
		logger.V(1).Info("NetworkPolicy reconciliation completed",
			"outcome", "success",
			"policy_count", policyCount,
			"node_count", nodeCount,
		)
	}()

	var policies networkingv1.NetworkPolicyList
	if err := r.Client.List(ctx, &policies); err != nil {
		return ctrl.Result{}, fmt.Errorf("list NetworkPolicies: %w", err)
	}
	policyCount = len(policies.Items)
	var pods corev1.PodList
	if err := r.Client.List(ctx, &pods); err != nil {
		return ctrl.Result{}, fmt.Errorf("list Pods: %w", err)
	}
	var nodes corev1.NodeList
	if err := r.Client.List(ctx, &nodes); err != nil {
		return ctrl.Result{}, fmt.Errorf("list Nodes: %w", err)
	}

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

	byNode := make(map[string]map[string]*sharednp.Policy, len(nodeNames))
	for _, node := range nodeNames {
		byNode[node] = make(map[string]*sharednp.Policy)
	}
	triggerFound := false
	for i := range policies.Items {
		policy := &policies.Items[i]
		if policy.Namespace == req.Namespace && policy.Name == req.Name && req.Name != "" {
			logger.V(1).Info("NetworkPolicy observed in cache",
				"namespace", policy.Namespace,
				"name", policy.Name,
				"generation", policy.Generation,
				"resourceVersion", policy.ResourceVersion,
			)
			triggerFound = true
		}
		selector, err := metav1.LabelSelectorAsSelector(&policy.Spec.PodSelector)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("invalid selector for %s/%s: %w", policy.Namespace, policy.Name, err)
		}
		policyKey := policy.Namespace + "/" + policy.Name
		for _, pod := range podsByNamespace[policy.Namespace] {
			if pod.Spec.HostNetwork || !selector.Matches(labels.Set(pod.Labels)) {
				continue
			}
			nodePolicies := byNode[pod.Spec.NodeName]
			compiled := nodePolicies[policyKey]
			if compiled == nil {
				compiled = &sharednp.Policy{
					Namespace: policy.Namespace, Name: policy.Name, UID: string(policy.UID),
					Generation: policy.Generation, PodSelector: policy.Spec.PodSelector,
					PolicyTypes: policy.Spec.PolicyTypes, Ingress: policy.Spec.Ingress, Egress: policy.Spec.Egress,
				}
				nodePolicies[policyKey] = compiled
			}
			podRef := sharednp.PodReference{Namespace: pod.Namespace, Name: pod.Name, UID: string(pod.UID),
				PodIP: pod.Status.PodIP}
			for _, podIP := range pod.Status.PodIPs {
				podRef.PodIPs = append(podRef.PodIPs, podIP.IP)
			}
			compiled.SelectedPods = append(compiled.SelectedPods, podRef)
		}
	}
	if req.Name != "" && !triggerFound {
		logger.V(1).Info("NetworkPolicy request no longer present in cache",
			"outcome", "deleted_or_stale",
		)
	}

	for _, node := range nodeNames {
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
			return ctrl.Result{}, fmt.Errorf("hash node %s policy snapshot: %w", node, err)
		}
		digest := sha256.Sum256(canonical)
		config.Revision = hex.EncodeToString(digest[:])
		if err := r.Publisher.Publish(ctx, config); err != nil {
			return ctrl.Result{}, fmt.Errorf("publish policy config for node %s: %w", node, err)
		}
	}
	return ctrl.Result{}, nil
}

func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := ctrl.NewControllerManagedBy(mgr).
		For(&networkingv1.NetworkPolicy{}).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(
			func(ctx context.Context, obj client.Object) []reconcile.Request {
				var policies networkingv1.NetworkPolicyList
				if err := r.Client.List(ctx, &policies, client.InNamespace(obj.GetNamespace())); err != nil {
					return nil
				}
				requests := make([]reconcile.Request, 0, len(policies.Items))
				for i := range policies.Items {
					requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&policies.Items[i])})
				}
				// A namespace may gain its first NetworkPolicy after a pod exists; the
				// NetworkPolicy watch handles that transition. This pod watch handles
				// scheduling/label changes once at least one policy exists there.
				return requests
			})).
		Complete(r); err != nil {
		return err
	}

	ctrlLog.Log.WithName("networkpolicy").Info("NetworkPolicy watch registered",
		"apiVersion", networkingv1.SchemeGroupVersion.String(),
		"kind", "NetworkPolicy",
		"additionalWatchKinds", []string{"v1/Pod"},
	)
	return nil
}

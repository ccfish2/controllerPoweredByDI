package networkpolicy

import (
	"fmt"
	"net"
	"sort"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	clusterNetworkPolicyAPIVersion = "policy.networking.k8s.io/v1alpha2"
	clusterNetworkPolicyKind       = "ClusterNetworkPolicy"
)

func addClusterNetworkPolicyToScheme(scheme *runtime.Scheme) {
	gv := schema.GroupVersion{Group: "policy.networking.k8s.io", Version: "v1alpha2"}
	scheme.AddKnownTypeWithName(gv.WithKind(clusterNetworkPolicyKind), &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gv.WithKind("ClusterNetworkPolicyList"), &unstructured.UnstructuredList{})
	metav1.AddToGroupVersion(scheme, gv)
}

func clusterNetworkPolicyObject() *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]interface{}{}}
	obj.SetAPIVersion(clusterNetworkPolicyAPIVersion)
	obj.SetKind(clusterNetworkPolicyKind)
	return obj
}

func clusterNetworkPolicyList() *unstructured.UnstructuredList {
	list := &unstructured.UnstructuredList{Object: map[string]interface{}{}}
	list.SetAPIVersion(clusterNetworkPolicyAPIVersion)
	list.SetKind("ClusterNetworkPolicyList")
	return list
}

// translateClusterNetworkPolicies converts the v1alpha2 ClusterNetworkPolicy
// resource into the node snapshot contract. It intentionally supports only
// namespace and pod selectors plus TCP/UDP numeric ports and egress named
// destination ports; unknown peer/protocol forms fail reconciliation instead
// of silently broadening access.
func translateClusterNetworkPolicies(items []unstructured.Unstructured, podsByNamespace map[string][]*corev1.Pod, namespaces map[string]*corev1.Namespace, byNode map[string]map[string]*sharednp.Policy) error {
	policies := append([]unstructured.Unstructured(nil), items...)
	sort.Slice(policies, func(i, j int) bool {
		ti, _, _ := unstructured.NestedString(policies[i].Object, "spec", "tier")
		tj, _, _ := unstructured.NestedString(policies[j].Object, "spec", "tier")
		if ti != tj {
			return ti < tj
		}
		pi := clusterPolicyPriority(policies[i].Object)
		pj := clusterPolicyPriority(policies[j].Object)
		if pi != pj {
			return pi < pj
		}
		return policies[i].GetName() < policies[j].GetName()
	})
	for i := range policies {
		obj := &policies[i]
		tier, found, err := unstructured.NestedString(obj.Object, "spec", "tier")
		if err != nil || !found || (tier != "Admin" && tier != "Baseline") {
			return fmt.Errorf("ClusterNetworkPolicy %s has unsupported or missing spec.tier (want Admin or Baseline)", obj.GetName())
		}
		priorityValue, priorityFound, priorityErr := unstructured.NestedFieldNoCopy(obj.Object, "spec", "priority")
		priority, priorityOK := integerValue(priorityValue)
		if priorityErr != nil || !priorityFound || !priorityOK || priority < 0 || priority > 1000 {
			return fmt.Errorf("ClusterNetworkPolicy %s has invalid spec.priority", obj.GetName())
		}
		subject, found, err := unstructured.NestedMap(obj.Object, "spec", "subject")
		if err != nil || !found {
			return fmt.Errorf("ClusterNetworkPolicy %s: spec.subject is required", obj.GetName())
		}
		nsSelectorMap, found := subject["namespaces"].(map[string]interface{})
		if !found {
			return fmt.Errorf("ClusterNetworkPolicy %s: only subject.namespaces is supported; subject.pods is not implemented", obj.GetName())
		}
		nsSelector, err := selectorFromMap(nsSelectorMap)
		if err != nil {
			return fmt.Errorf("ClusterNetworkPolicy %s subject selector: %w", obj.GetName(), err)
		}
		selectedNamespaces := make(map[string]bool)
		for name, ns := range namespaces {
			if nsSelector.Matches(labels.Set(ns.Labels)) {
				selectedNamespaces[name] = true
			}
		}

		ingress, err := compileClusterRules(obj, "ingress", "from", podsByNamespace, namespaces)
		if err != nil {
			return err
		}
		egress, err := compileClusterRules(obj, "egress", "to", podsByNamespace, namespaces)
		if err != nil {
			return err
		}
		source := tier
		for nsName := range selectedNamespaces {
			for _, pod := range podsByNamespace[nsName] {
				if pod.Spec.HostNetwork || pod.Spec.NodeName == "" {
					continue
				}
				p := byNode[pod.Spec.NodeName]["cnp/"+obj.GetName()]
				if p == nil {
					p = &sharednp.Policy{Source: source, Priority: int32(priority), Namespace: "", Name: obj.GetName(), UID: string(obj.GetUID()), Generation: obj.GetGeneration()}
					byNode[pod.Spec.NodeName]["cnp/"+obj.GetName()] = p
				}
				p.SelectedPods = append(p.SelectedPods, podReference(pod))
				p.AdminIngress = append([]sharednp.CompiledAdminRule(nil), ingress...)
				p.AdminEgress = append([]sharednp.CompiledAdminRule(nil), egress...)
			}
		}
	}
	return nil
}

func clusterPolicyPriority(object map[string]interface{}) int64 {
	value, _, _ := unstructured.NestedFieldNoCopy(object, "spec", "priority")
	priority, _ := integerValue(value)
	return priority
}

func integerValue(value interface{}) (int64, bool) {
	switch number := value.(type) {
	case int:
		return int64(number), true
	case int32:
		return int64(number), true
	case int64:
		return number, true
	case float64:
		if number == float64(int64(number)) {
			return int64(number), true
		}
	}
	return 0, false
}

func selectorFromMap(raw map[string]interface{}) (labels.Selector, error) {
	if raw == nil {
		return nil, fmt.Errorf("selector is missing")
	}
	data, err := runtimeMapToLabelSelector(raw)
	if err != nil {
		return nil, err
	}
	return metav1.LabelSelectorAsSelector(data)
}

func runtimeMapToLabelSelector(raw map[string]interface{}) (*metav1.LabelSelector, error) {
	selector := &metav1.LabelSelector{}
	if v, ok := raw["matchLabels"].(map[string]interface{}); ok {
		selector.MatchLabels = make(map[string]string, len(v))
		for k, value := range v {
			str, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("matchLabels.%s must be a string", k)
			}
			selector.MatchLabels[k] = str
		}
	}
	if rawExpressions, exists := raw["matchExpressions"]; exists {
		v, ok := rawExpressions.([]interface{})
		if !ok {
			// Be tolerant of the shorthand object used in the upstream tenant
			// story example; the CRD schema itself expects an array.
			if one, isMap := rawExpressions.(map[string]interface{}); isMap {
				v = []interface{}{one}
			} else {
				return nil, fmt.Errorf("matchExpressions must be an array")
			}
		}
		for _, item := range v {
			m, ok := item.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("matchExpressions entry must be an object")
			}
			key, _ := m["key"].(string)
			op, _ := m["operator"].(string)
			expr := metav1.LabelSelectorRequirement{Key: key, Operator: metav1.LabelSelectorOperator(op)}
			if vals, ok := m["values"].([]interface{}); ok {
				for _, value := range vals {
					str, ok := value.(string)
					if !ok {
						return nil, fmt.Errorf("matchExpressions values must be strings")
					}
					expr.Values = append(expr.Values, str)
				}
			}
			selector.MatchExpressions = append(selector.MatchExpressions, expr)
		}
	}
	return selector, nil
}

func compileClusterRules(obj *unstructured.Unstructured, direction, peerField string, podsByNamespace map[string][]*corev1.Pod, namespaces map[string]*corev1.Namespace) ([]sharednp.CompiledAdminRule, error) {
	rawRules, found, err := unstructured.NestedSlice(obj.Object, "spec", direction)
	if err != nil {
		return nil, fmt.Errorf("ClusterNetworkPolicy %s spec.%s: %w", obj.GetName(), direction, err)
	}
	if !found {
		return nil, nil
	}
	out := make([]sharednp.CompiledAdminRule, 0, len(rawRules))
	for ri, raw := range rawRules {
		rule, ok := raw.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("ClusterNetworkPolicy %s %s[%d] must be an object", obj.GetName(), direction, ri)
		}
		action, _ := rule["action"].(string)
		if action != "Accept" && action != "Deny" && action != "Pass" {
			return nil, fmt.Errorf("ClusterNetworkPolicy %s %s[%d]: unsupported action %q", obj.GetName(), direction, ri, action)
		}
		compiled := sharednp.CompiledAdminRule{Action: action, RuleIndex: ri}
		compiled.Name, _ = rule["name"].(string)
		peers, ok := rule[peerField].([]interface{})
		if !ok || len(peers) == 0 {
			return nil, fmt.Errorf("ClusterNetworkPolicy %s %s[%d].%s must contain at least one peer", obj.GetName(), direction, ri, peerField)
		}
		for pi, rawPeer := range peers {
			peer, ok := rawPeer.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("ClusterNetworkPolicy %s %s[%d].%s[%d] must be an object", obj.GetName(), direction, ri, peerField, pi)
			}
			if peer["namespaces"] == nil && peer["pods"] == nil {
				// The API spec requires exactly one peer selector. Fail closed:
				// Accept matches nothing; Deny/Pass become Deny-all.
				if action != "Accept" {
					compiled.Action = "Deny"
					compiled.AllPeers = true
					compiled.Peers = nil
					compiled.Ports = nil
					compiled.HasNamedPorts = false
					compiled.PeerPorts = nil
					break
				}
				continue
			}
			ips, all, err := resolveClusterPeer(peer, podsByNamespace, namespaces)
			if err != nil {
				return nil, fmt.Errorf("ClusterNetworkPolicy %s %s[%d].%s[%d]: %w", obj.GetName(), direction, ri, peerField, pi, err)
			}
			compiled.AllPeers = compiled.AllPeers || all
			compiled.Peers = append(compiled.Peers, ips...)
		}
		sort.Strings(compiled.Peers)
		compiled.Peers = uniqueStrings(compiled.Peers)
		var namedPorts []string
		compiled.Ports, namedPorts, err = compileClusterProtocols(rule["protocols"])
		if err != nil {
			return nil, fmt.Errorf("ClusterNetworkPolicy %s %s[%d]: %w", obj.GetName(), direction, ri, err)
		}
		if len(namedPorts) > 0 {
			compiled.HasNamedPorts = true
			if direction != "egress" {
				return nil, fmt.Errorf("ClusterNetworkPolicy %s %s[%d]: destinationNamedPort is currently supported only for egress pod peers", obj.GetName(), direction, ri)
			}
			compiled.PeerPorts = make(map[string][]sharednp.CompiledPort)
			for _, rawPeer := range peers {
				peer := rawPeer.(map[string]interface{})
				peerPods, peerErr := resolveClusterPeerPods(peer, podsByNamespace, namespaces)
				if peerErr != nil {
					return nil, fmt.Errorf("ClusterNetworkPolicy %s %s[%d] named port peer: %w", obj.GetName(), direction, ri, peerErr)
				}
				for _, pod := range peerPods {
					for _, container := range pod.Spec.Containers {
						for _, containerPort := range container.Ports {
							for _, named := range namedPorts {
								if containerPort.Name != named || containerPort.ContainerPort < 1 || containerPort.ContainerPort > 65535 {
									continue
								}
								protocol := containerPort.Protocol
								if protocol == "" {
									protocol = corev1.ProtocolTCP
								}
								if protocol != corev1.ProtocolTCP && protocol != corev1.ProtocolUDP {
									return nil, fmt.Errorf("ClusterNetworkPolicy %s %s[%d]: named port %q uses unsupported protocol %q", obj.GetName(), direction, ri, named, protocol)
								}
								cp := sharednp.CompiledPort{Protocol: string(protocol), Port: containerPort.ContainerPort}
								for _, ip := range append([]string{pod.Status.PodIP}, podIPs(pod)...) {
									if parsed := net.ParseIP(ip); parsed != nil {
										normalized := parsed.String()
										compiled.PeerPorts[normalized] = append(compiled.PeerPorts[normalized], cp)
									}
								}
							}
						}
					}
				}
			}
		}
		out = append(out, compiled)
	}
	return out, nil
}

func resolveClusterPeer(peer map[string]interface{}, podsByNamespace map[string][]*corev1.Pod, namespaces map[string]*corev1.Namespace) ([]string, bool, error) {
	pods, err := resolveClusterPeerPods(peer, podsByNamespace, namespaces)
	if err != nil {
		return nil, false, err
	}
	var ips []string
	for _, pod := range pods {
		ips = append(ips, podIPs(pod)...)
		if pod.Status.PodIP != "" {
			ips = append(ips, pod.Status.PodIP)
		}
	}
	return normalizeIPs(ips), false, nil
}

func resolveClusterPeerPods(peer map[string]interface{}, podsByNamespace map[string][]*corev1.Pod, namespaces map[string]*corev1.Namespace) ([]*corev1.Pod, error) {
	if raw, ok := peer["namespaces"].(map[string]interface{}); ok {
		selector, err := selectorFromMap(raw)
		if err != nil {
			return nil, err
		}
		var selected []*corev1.Pod
		for name, ns := range namespaces {
			if !selector.Matches(labels.Set(ns.Labels)) {
				continue
			}
			for _, pod := range podsByNamespace[name] {
				if !pod.Spec.HostNetwork {
					selected = append(selected, pod)
				}
			}
		}
		return selected, nil
	}
	if raw, ok := peer["pods"].(map[string]interface{}); ok {
		nsRaw, ok := raw["namespaceSelector"].(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("pods.namespaceSelector is required")
		}
		podRaw, ok := raw["podSelector"].(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("pods.podSelector is required")
		}
		nsSel, err := selectorFromMap(nsRaw)
		if err != nil {
			return nil, err
		}
		podSel, err := selectorFromMap(podRaw)
		if err != nil {
			return nil, err
		}
		var selected []*corev1.Pod
		for nsName, ns := range namespaces {
			if !nsSel.Matches(labels.Set(ns.Labels)) {
				continue
			}
			for _, pod := range podsByNamespace[nsName] {
				if !pod.Spec.HostNetwork && podSel.Matches(labels.Set(pod.Labels)) {
					selected = append(selected, pod)
				}
			}
		}
		return selected, nil
	}
	return nil, fmt.Errorf("unsupported or empty peer; only namespaces and pods selectors are implemented")
}

func normalizeIPs(ips []string) []string {
	out := make([]string, 0, len(ips))
	for _, raw := range ips {
		if ip := net.ParseIP(raw); ip != nil {
			out = append(out, ip.String())
		}
	}
	sort.Strings(out)
	return uniqueStrings(out)
}

func compileClusterProtocols(raw interface{}) ([]sharednp.CompiledPort, []string, error) {
	if raw == nil {
		return nil, nil, nil
	}
	protocols, ok := raw.([]interface{})
	if !ok {
		return nil, nil, fmt.Errorf("protocols must be an array")
	}
	var out []sharednp.CompiledPort
	var namedPorts []string
	for i, item := range protocols {
		m, ok := item.(map[string]interface{})
		if !ok {
			return nil, nil, fmt.Errorf("protocols[%d] must be an object", i)
		}
		if named, ok := m["destinationNamedPort"]; ok {
			name, valid := named.(string)
			if !valid || name == "" {
				return nil, nil, fmt.Errorf("protocols[%d].destinationNamedPort must be a non-empty string", i)
			}
			namedPorts = append(namedPorts, name)
			continue
		}
		for _, proto := range []string{"tcp", "udp"} {
			if val, ok := m[proto].(map[string]interface{}); ok {
				portMap, ok := val["destinationPort"].(map[string]interface{})
				if !ok {
					return nil, nil, fmt.Errorf("protocols[%d].%s.destinationPort is required", i, proto)
				}
				number, ok := integerValue(portMap["number"])
				if !ok || number < 1 || number > 65535 {
					return nil, nil, fmt.Errorf("protocols[%d] has invalid %s destinationPort", i, proto)
				}
				out = append(out, sharednp.CompiledPort{Protocol: map[string]string{"tcp": "TCP", "udp": "UDP"}[proto], Port: int32(number)})
			}
		}
		if _, tcp := m["tcp"]; !tcp {
			if _, udp := m["udp"]; !udp {
				return nil, nil, fmt.Errorf("protocols[%d]: only TCP and UDP numeric ports are implemented", i)
			}
		}
	}
	return out, namedPorts, nil
}

func podReference(pod *corev1.Pod) sharednp.PodReference {
	return sharednp.PodReference{Namespace: pod.Namespace, Name: pod.Name, UID: string(pod.UID), PodIP: pod.Status.PodIP, PodIPs: podIPs(pod), Labels: pod.Labels}
}

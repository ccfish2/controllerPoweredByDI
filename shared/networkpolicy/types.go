// Package networkpolicy contains the versioned controller-to-node policy contract.
package networkpolicy

import (
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	ProtocolVersion             = "v1alpha1"
	MessageTypeNodePolicyConfig = "NodePolicyConfig"
)

// NodePolicyConfig is a complete desired-state snapshot for one node.
// Revision is a deterministic content digest. The stream is ordered; reconnecting
// agents receive a fresh snapshot rather than relying on an in-memory sequence.
type NodePolicyConfig struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	NodeName   string   `json:"nodeName"`
	Revision   string   `json:"revision"`
	Policies   []Policy `json:"policies"`
}

type Policy struct {
	Source          string                                  `json:"source,omitempty"` // KubernetesNetworkPolicy, Admin, or Baseline.
	Priority        int32                                   `json:"priority,omitempty"`
	AdminIngress    []CompiledAdminRule                     `json:"adminIngress,omitempty"`
	AdminEgress     []CompiledAdminRule                     `json:"adminEgress,omitempty"`
	Namespace       string                                  `json:"namespace"`
	Name            string                                  `json:"name"`
	UID             string                                  `json:"uid,omitempty"`
	Generation      int64                                   `json:"generation,omitempty"`
	PodSelector     metav1.LabelSelector                    `json:"podSelector"`
	PolicyTypes     []networkingv1.PolicyType               `json:"policyTypes,omitempty"`
	Ingress         []networkingv1.NetworkPolicyIngressRule `json:"ingress,omitempty"`
	CompiledIngress []CompiledIngressRule                   `json:"compiledIngress,omitempty"`
	Egress          []networkingv1.NetworkPolicyEgressRule  `json:"egress,omitempty"`
	SelectedPods    []PodReference                          `json:"selectedPods,omitempty"`
}

// CompiledIngressRule contains source pod IPs resolved by the controller. Empty
// FromAll explicitly represents an omitted From clause; empty FromIPs with
// FromAll=false means a selector currently matches no source pods. Empty Ports means all ports.
type CompiledIngressRule struct {
	FromAll bool           `json:"fromAll,omitempty"`
	FromIPs []string       `json:"fromIPs,omitempty"`
	Ports   []CompiledPort `json:"ports,omitempty"`
}

// CompiledAdminRule is a selector-resolved ClusterNetworkPolicy rule. Peers
// contain source IPs for ingress and destination IPs for egress. AllPeers is
// an explicit wildcard match; an empty peer list never means wildcard.
type CompiledAdminRule struct {
	Name          string                    `json:"name,omitempty"`
	Action        string                    `json:"action"` // Accept, Deny, or Pass.
	Peers         []string                  `json:"peers,omitempty"`
	AllPeers      bool                      `json:"allPeers,omitempty"`
	Ports         []CompiledPort            `json:"ports,omitempty"`
	PeerPorts     map[string][]CompiledPort `json:"peerPorts,omitempty"`
	HasNamedPorts bool                      `json:"hasNamedPorts,omitempty"`
	RuleIndex     int                       `json:"ruleIndex"`
}

type CompiledPort struct {
	Protocol string `json:"protocol"`
	Port     int32  `json:"port"`
	EndPort  int32  `json:"endPort,omitempty"`
}

type PodReference struct {
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	UID       string            `json:"uid,omitempty"`
	PodIP     string            `json:"podIP,omitempty"`
	PodIPs    []string          `json:"podIPs,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// Message is the v1alpha1 policy snapshot envelope encoded as protobuf Struct.
type Message struct {
	ProtocolVersion string            `json:"protocolVersion"`
	Type            string            `json:"type"`
	NodeName        string            `json:"nodeName"`
	Revision        string            `json:"revision"`
	Payload         *NodePolicyConfig `json:"payload,omitempty"`
}

// AgentStatusMessage acknowledges whether the agent applied a complete snapshot.
type AgentStatusMessage struct {
	NodeName string
	Revision string
	Applied  bool
	Message  string
}

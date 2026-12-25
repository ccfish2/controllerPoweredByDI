# Node Agent

The Node Agent is one Go process with one selected L3/L4 enforcement backend
and a Proxy Manager for Envoy configuration.

## Backend selection

Set `NODE_AGENT_BACKEND=ebpf` (the default) or `NODE_AGENT_BACKEND=nftables`.
The selection is exclusive; there is no automatic fallback.

The eBPF backend loads CO-RE TC classifiers and attaches them to host-side
workload veths. It translates the existing backend-independent node snapshot
into endpoint-indexed IPv4/IPv6 rules, pins the maps in bpffs, and atomically
switches the active generation after the new maps are populated.

Implemented packet-policy behavior:

- Admin tier: ordered `Accept`, `Deny`, and `Pass` rules for ingress and egress.
- Standard Kubernetes NetworkPolicy: combined ingress allow rules and
  per-endpoint ingress isolation/default deny.
- Baseline tier: ordered `Accept`, `Deny`, and `Pass` rules.
- Peer matching: resolved Pod IPs, IPv4/IPv6 CIDRs present in the snapshot,
  wildcard peers, TCP/UDP destination ports, and numeric port ranges.
- TC direction mapping: host-veth ingress evaluates Pod egress; host-veth
  egress evaluates Pod ingress.

## Explicit limitations

- Standard Kubernetes NetworkPolicy egress isolation is not implemented and
  snapshots containing it are rejected.
- Standard NetworkPolicy `ipBlock` peers are rejected by the current controller
  compiler before reaching the Node Agent.
- The current ClusterNetworkPolicy controller compiler resolves namespace/pod
  selectors to Pod IPs; it does not provide arbitrary CIDR peers.
- Host-network Pods are excluded from the node snapshot and are not enforced.
- Endpoint identity is currently based on Pod IP, not a veth-to-Pod identity
  binding. The CNI must prevent workload IP spoofing for this assumption to
  hold; interface-bound identity is a follow-up hardening item.
- IPv6 extension headers are walked with a bounded parser. Non-initial
  fragments for policy-selected endpoints are dropped because there is no
  fragment cache yet.
- The rule compiler is capped at 256 rules per endpoint and 16,384 rules per
  node snapshot. Larger snapshots fail and are not acknowledged.
- The current TC implementation does not provide conntrack state handling or
  L7 inspection. Envoy remains responsible for proxy-based policy features.

The policy controller sends backend-independent node snapshots over the
existing gRPC stream. The Node Agent only acknowledges a revision after the
selected packet backend and any required proxy configuration have been applied.
The eBPF manager also reconciles workload-veth attachments every two seconds so
Pods created after a policy revision receive TC hooks without requiring a new
policy event.

### Linux 5.4 verifier compatibility

The TC implementation keeps packet parsing and policy evaluation in separate
BPF-to-BPF subprograms. Policy evaluation performs one bounded walk over the
endpoint's sorted rule list instead of independently walking that list once
per policy tier. Prefix and rule matching are separate subprograms as well,
which avoids duplicating their branch-heavy logic in both TC entry points.
These changes reduce verifier state exploration on older kernels while
preserving the existing userspace rule ordering and generation-switched map
contract. The implementation still enforces the documented 256-rule-per-
endpoint limit; oversized snapshots are rejected by the Go manager.

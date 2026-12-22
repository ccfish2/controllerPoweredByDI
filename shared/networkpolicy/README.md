# Controller-to-agent NetworkPolicy stream

The `NodeAgentControl/Connect` RPC is a bidirectional gRPC stream. Its v1alpha1
messages are `google.protobuf.Struct` values with a stable JSON-shaped contract.
The controller sends complete desired-state snapshots; an agent reconnecting
with the same node name receives the latest snapshot rather than replaying
intermediate revisions.

## Message flow

1. Agent sends `AgentHello` once after opening the stream.
2. Controller registers that stream for the named node and sends its newest
   `NodePolicyConfig`; subsequent controller reconciles replace any queued
   obsolete snapshot with the latest one.
3. Agent applies each snapshot in order: prepare proxy configuration, apply
   nftables, commit proxy configuration.
4. Agent sends `AgentStatus` for that revision after reconciliation succeeds or
   fails. The controller stores the latest ACK for the current desired revision
   in memory; stale ACKs are ignored. Status is not persisted to Kubernetes.

## Wire messages

Agent hello:

```json
{
  "protocolVersion": "v1alpha1",
  "type": "AgentHello",
  "nodeName": "worker-a"
}
```

Controller snapshot:

```json
{
  "protocolVersion": "v1alpha1",
  "type": "NodePolicyConfig",
  "nodeName": "worker-a",
  "revision": "sha256-content-digest",
  "payload": {
    "apiVersion": "v1alpha1",
    "kind": "NodePolicyConfig",
    "nodeName": "worker-a",
    "revision": "sha256-content-digest",
    "policies": []
  }
}
```

The payload is a complete snapshot for one node. Each policy carries its
namespace/name, selector, policy types and rules, plus the selected pod
references and IP addresses needed by the node agent. The revision is the
controller's deterministic digest for that snapshot.

Agent acknowledgement:

```json
{
  "protocolVersion": "v1alpha1",
  "type": "AgentStatus",
  "nodeName": "worker-a",
  "revision": "sha256-content-digest",
  "applied": true,
  "message": ""
}
```

`applied` means the agent's complete reconcile sequence returned successfully;
it is not a dataplane traffic probe. The current nftables prototype supports
default-deny ingress and an ingress rule with no peers or ports (allow all).
Other ingress allow rules and egress policies are rejected until implemented.
The gRPC transport currently uses plaintext credentials and is for development
only.

The node-agent process reads `NODE_NAME` and `CONTROLLER_ADDRESS` from its
environment. `NFT_BINARY` defaults to `nft`, `NFTABLES_DRY_RUN` defaults to
`false`, and `ENVOY_ADMIN_ADDRESS` defaults to `http://127.0.0.1:9901`.


## ClusterNetworkPolicy v1alpha2 (administrative tiers)

The controller also watches cluster-scoped `policy.networking.k8s.io/v1alpha2`
`ClusterNetworkPolicy` resources. `spec.tier: Admin` is evaluated before
namespaced Kubernetes NetworkPolicy; `spec.tier: Baseline` is evaluated after
it. Within each CNP tier, lower numeric `spec.priority` wins and rules retain
their declaration order. `Accept` and `Deny` are terminal verdicts. `Pass`
returns from the current CNP tier chain so the next tier is evaluated.

The current L3/L4 translator supports namespace subjects, namespace peers,
pod peers with namespace and pod selectors, TCP/UDP numeric destination ports
for ingress and egress, and experimental `destinationNamedPort` resolution for
egress pod peers using the destination Pods' declared container ports. It
rejects ingress named ports, SCTP, network/CIDR peers, domain-name peers, and
pod subjects until those semantics are implemented. A peer with no selector is treated fail-closed:
`Accept` matches no traffic, while `Deny`/`Pass` is compiled as deny-all, as
required by the API's fail-closed guidance. The `tenant_isolate.yaml` upstream
story includes an intentionally unimplemented peer and therefore exercises
this fail-closed behavior rather than same-tenant matching.

The node agent owns four nftables chains in `inet dolphin_np`: `forward`,
`admin`, `standard`, and `baseline`. The forward chain jumps through them in
tier order. The controller's ClusterRole needs `get`, `list`, and `watch` on
`policy.networking.k8s.io/clusternetworkpolicies`, and the v1alpha2 CRD must be
installed before enabling the controller.

Standard NetworkPolicy egress enforcement remains outside this implementation
slice. Consequently, an Admin-tier egress `Pass` verdict is correctly emitted
as a handoff to the next tier, but an existing standard NetworkPolicy egress
policy is still rejected by the current reconciler rather than enforced. Do
not treat the `delegate_to_existing_np.yaml` scenario as fully validated until
standard NetworkPolicy egress support is added.

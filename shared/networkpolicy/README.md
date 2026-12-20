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

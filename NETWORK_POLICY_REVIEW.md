# NetworkPolicy controller / node-agent implementation review

## Added in this change

- Existing `networkpolicy.Cell` remains inside `WithLeaderLifecycle` in the existing operator.
- Operator starts a bidirectional gRPC server on `:50051` and uses a per-node latest-snapshot hub.
- Node Agent opens the gRPC stream, identifies itself by Kubernetes node name, receives full snapshots, reconciles, and reports status.
- Node Agent is one Go process. `agent/nftables` and `agent/proxy` are internal packages.
- Envoy is a sidecar container in the same DaemonSet Pod. The official upstream image is used; Admin binds to loopback.
- Makefile builds `dolphin-operator` and `node-agent`; a separate node-agent Dockerfile/image target is included.
- Helm chart adds the operator gRPC Service, optional Node Agent DaemonSet, and Envoy bootstrap ConfigMap.

## Enforcement scope (important)

The initial nftables compiler only handles ingress isolation with no ingress allow rules (deny-all ingress) for selected Pod IPs. It rejects egress policies and ingress allow rules. It owns `inet dolphin_np` and manages only its `forward` chain (priority `-10`, after conntrack and before the conventional filter priority). Validate chain priority and Flannel datapath interaction in a disposable cluster before enabling the DaemonSet.

The Proxy Manager is an internal extension point. Standard Kubernetes NetworkPolicy is L3/L4, so it does not currently configure Envoy. The Envoy sidecar starts with an admin endpoint on `127.0.0.1:9901`; xDS server/configuration is a follow-up implementation, not yet wired.

## Transport and scale boundaries

- The gRPC protocol currently uses `google.protobuf.Struct` as a review-stage envelope, not generated `.proto` messages; send/receive limits are set to 32 MiB.
- Transport is plaintext/insecure for development. Add mTLS and verify the node identity before production.
- StreamHub coalesces updates to the latest complete snapshot per node and replays the latest snapshot after reconnect.
- The controller reconciler currently lists all NetworkPolicies, Pods and Nodes per event; replace with indexed incremental compilation and coalescing workqueues before large-cluster rollout.
- The chart requires `replicaCount: 1` while the leader-scoped gRPC server is behind a ClusterIP Service. A leader-aware endpoint is needed before scaling operator replicas with Node Agent enabled.
- The DaemonSet is disabled by default (`nodeAgent.enabled=false`) until enforcement semantics and CNI interaction are validated.

## Build / validation

```bash
make dolphin-operator node-agent
make docker-node-agent-image IMAGE_TAG=<tag>

# API-server-backed controller test (envtest binaries required)
KUBEBUILDER_ASSETS=/path/to/kubebuilder/bin \
  go test ./operator/pkg/networkpolicy -run 'TestNetworkPolicyToNodeConfigEnvtest|TestNodeAgentBidirectionalStreamReceivesLatestSnapshot' -v

go test ./agent/...
```

The review environment had Go 1.23.2, while this repository declares Go 1.27.1. The required toolchain could not be downloaded in this environment, so Go compilation/tests were not run here. `gofmt` parsing and Helm template syntax/YAML checks were run; use the repository's Go 1.27.1 toolchain and Helm CLI for final CI validation.

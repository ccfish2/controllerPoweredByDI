# Node Agent

The Node Agent is one Go process with one selected L3/L4 enforcement backend
and a Proxy Manager for Envoy configuration.

## Backend selection

Set `NODE_AGENT_BACKEND=ebpf` (the default) or `NODE_AGENT_BACKEND=nftables`.
The selection is exclusive; there is no automatic fallback. `nftables` remains
the currently implemented backend. `agent/ebpf` is currently a fail-closed
scaffold and returns an explicit not-implemented error until eBPF program
loading, hook attachment, identity maps and policy maps are implemented.

## Intended responsibilities

- eBPF: kernel L3/L4 enforcement and redirect/mark decisions for traffic that
  requires L7 inspection.
- nftables: compatibility L3/L4 backend selected explicitly.
- Proxy Manager + Envoy sidecar: application-layer HTTP/gRPC and DNS-aware
  enforcement when the policy requires it.

The policy controller sends backend-independent node snapshots over the
existing gRPC stream. The Node Agent must only acknowledge a revision after the
selected packet backend and any required proxy configuration have been applied.

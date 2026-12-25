# Node Agent

The Node Agent is one Go process with one selected L3/L4 enforcement backend
and a Proxy Manager for Envoy configuration.

## Backend selection

Set `NODE_AGENT_BACKEND=ebpf` (the default) or `NODE_AGENT_BACKEND=nftables`.
The selection is exclusive; there is no automatic fallback. `nftables` remains
the currently implemented backend. `agent/ebpf` now contains a CO-RE TC loader,
per-veth ingress/egress attachment lifecycle, and a pinned interface verdict map.
The shipped TC program is currently pass-through only. Non-empty policy snapshots
return an explicit error and are not acknowledged; this is not yet a production
NetworkPolicy enforcement backend.

## Intended responsibilities

- eBPF: CO-RE TC program loading, per-veth attachment lifecycle and the kernel map foundation. Policy translation and L3/L4 deny/allow rules remain the next implementation milestone.
- nftables: compatibility L3/L4 backend selected explicitly.
- Proxy Manager + Envoy sidecar: application-layer HTTP/gRPC and DNS-aware
  enforcement when the policy requires it.

The policy controller sends backend-independent node snapshots over the
existing gRPC stream. The Node Agent must only acknowledge a revision after the
selected packet backend and any required proxy configuration have been applied.

vagrant@dp:~$ sudo mkdir -p /sys/fs/bpf/dolphin
vagrant@dp:~$ sudo chown root:root /sys/fs/bpf/dolphin
vagrant@dp:~$ sudo chmod 700 /sys/fs/bpf/dolphin
vagrant@dp:~$ 

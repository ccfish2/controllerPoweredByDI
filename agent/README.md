# Network Policy Agent

This directory is the home for the standalone network policy agent described in
[Issue #42](https://github.com/ccfish2/controllerPoweredByDI/issues/42).

The agent is intentionally separate from `operator/`: it will consume Kubernetes
NetworkPolicy and CiliumNetworkPolicy resources, compile them into a dataplane-neutral
policy representation, and enforce that representation through a host backend (initially
iptables). It must not depend on the operator's controller lifecycle.

No agent implementation is moved here yet because the current repository snapshot does
not contain a network-policy compiler or iptables enforcement implementation to relocate.

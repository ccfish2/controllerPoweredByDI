# CiliumNetworkPolicy fixtures

Requires the Cilium `CiliumNetworkPolicy` CRD (`cilium.io/v2`). These fixtures
are inputs for the Cilium API translation and enforcement work, separate from
standard `networking.k8s.io/v1` NetworkPolicy tests. The current `test-cnp.sh`
only verifies API admission; Cilium policy translation/reconciliation is not
implemented yet.

- `basic-l3.yaml`: endpoint-selector and endpoint-peer TCP/5432 ingress rule.
- `basic-l7-http.yaml`: HTTP GET/path rule requiring L7 proxy enforcement.

The fixtures reuse the `np-test-db` and `np-test-front` namespaces and labels
created by `standardnp/test-standard-np.sh`.

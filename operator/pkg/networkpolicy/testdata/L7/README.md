# L7 verification cases

These cases require the CiliumNetworkPolicy CRD/API to be installed and the
Dolphin Node Agent to be running with the eBPF backend plus Envoy sidecar.
They are policy fixtures, not proof that L7 enforcement is implemented.

## Case 1: HTTP method/path

The test script first applies `workloads.yaml`: an HTTP server in `np-test-db`
labelled `app=l7-http-server`, plus an HTTP client in `np-test-front` labelled
`app=l7-http-client`. The server listens on TCP/8080 and returns HTTP 200 for
any path/method, so an Envoy 403 can be distinguished from an upstream response.

Expected traffic outcomes:

- `GET /allowed`: permitted.
- `GET /blocked`: denied by L7 policy.
- `POST /allowed`: denied by L7 policy.

## Case 2: DNS/FQDN

The script also applies a DNS client in `np-test-front` labelled
`app=l7-dns-client`. The cluster DNS pods are expected to carry the labels
`k8s-app=kube-dns` in `kube-system`; adjust the fixture if necessary.

Expected traffic outcomes:

- DNS query for `example.com`: permitted.
- DNS query for an unrelated name: denied by the DNS rule.
- TCP/443 to addresses learned for `example.com`: permitted.
- Egress to unrelated destinations: denied by the FQDN policy/isolation.

A valid end-to-end test must verify actual client traffic and Envoy/eBPF
redirection, not only successful policy admission or controller observation.

#!/usr/bin/env bash
set -Eeuo pipefail

DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
NAMESPACE="${CNP_NAMESPACE:-np-test-db}"

command -v kubectl >/dev/null 2>&1 || { echo "kubectl is required" >&2; exit 2; }
kubectl cluster-info >/dev/null 2>&1 || { echo "cannot access Kubernetes cluster" >&2; exit 2; }
kubectl get crd ciliumnetworkpolicies.cilium.io >/dev/null 2>&1 || {
  echo "CiliumNetworkPolicy CRD is not installed (cilium.io/v2)." >&2
  exit 2
}

cleanup() {
  kubectl -n "$NAMESPACE" delete ciliumnetworkpolicies.cilium.io cnp-basic-l3 cnp-basic-l7-http --ignore-not-found --wait=false >/dev/null 2>&1 || true
}
trap cleanup EXIT INT TERM

for fixture in basic-l3.yaml basic-l7-http.yaml; do
  echo "[APPLY] ${fixture}"
  kubectl apply -f "${DIR}/${fixture}"
  case "$fixture" in
    basic-l3.yaml) name=cnp-basic-l3 ;;
    basic-l7-http.yaml) name=cnp-basic-l7-http ;;
  esac
  kubectl -n "$NAMESPACE" get ciliumnetworkpolicies.cilium.io "$name" -o yaml >/dev/null
  echo "[PASS] ${fixture}: CiliumNetworkPolicy API accepted the fixture."
  kubectl -n "$NAMESPACE" delete ciliumnetworkpolicies.cilium.io "$name" --wait=true
done

echo "CNP API admission checks passed. Traffic enforcement must be verified separately with the standard/L7 traffic suites."


# [APPLY] basic-l3.yaml
# ciliumnetworkpolicy.cilium.io/cnp-basic-l3 created
# [PASS] basic-l3.yaml: CiliumNetworkPolicy API accepted the fixture.
# ciliumnetworkpolicy.cilium.io "cnp-basic-l3" deleted from np-test-db namespace
# [APPLY] basic-l7-http.yaml
# ciliumnetworkpolicy.cilium.io/cnp-basic-l7-http created
# [PASS] basic-l7-http.yaml: CiliumNetworkPolicy API accepted the fixture.
# ciliumnetworkpolicy.cilium.io "cnp-basic-l7-http" deleted from np-test-db namespace
# CNP API admission checks passed. Traffic enforcement must be verified separately with the standard/L7 traffic suites.
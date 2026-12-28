#!/usr/bin/env bash
set -Eeuo pipefail

DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
CASE="${1:-}"
CLIENT_NS="${L7_CLIENT_NAMESPACE:-np-test-front}"
CLIENT_POD="${L7_CLIENT_POD:-}"
TARGET_URL="${L7_TARGET_URL:-http://l7-http-server.np-test-db:8080}"
DNS_NAME="${L7_DNS_NAME:-example.com}"

usage() {
  echo "Usage: $0 http|dns" >&2
  echo "HTTP requires client pod with curl and target service at L7_TARGET_URL." >&2
  echo "DNS requires client pod with dig or nslookup and L7_DNS_NAME." >&2
  exit 2
}
[[ "$CASE" == http || "$CASE" == dns ]] || usage
command -v kubectl >/dev/null 2>&1 || { echo "kubectl is required" >&2; exit 2; }
kubectl apply -f "${DIR}/workloads.yaml"
kubectl -n np-test-db rollout status deployment/l7-http-server --timeout=180s
kubectl -n np-test-front wait --for=condition=Ready pod/l7-http-client pod/l7-dns-client --timeout=180s

if [[ "$CASE" == http ]]; then
  CLIENT_POD="${CLIENT_POD:-l7-http-client}"
  POLICY="${DIR}/http-method-path.yaml"
  kubectl apply -f "$POLICY"
  trap 'kubectl -n np-test-db delete ciliumnetworkpolicies.cilium.io l7-http-method-path --ignore-not-found --wait=false >/dev/null 2>&1 || true' EXIT
  sleep "${L7_POLICY_SETTLE_SECONDS:-5}"

  request() {
    local method="$1" path="$2" expected="$3" result
    result="$(kubectl exec -n "$CLIENT_NS" "$CLIENT_POD" -- curl -sS -o /dev/null -w '%{http_code}' -X "$method" "${TARGET_URL}${path}" --max-time 5 2>/dev/null || true)"
    case "$expected:$result" in
      allow:200) actual=allow ;;
      deny:403|deny:000) actual=deny ;;
      *) actual=unexpected ;;
    esac
    if [[ "$actual" != "$expected" ]]; then
      echo "FAIL: ${method} ${path}: expected ${expected}, got ${actual} (HTTP ${result:-000})" >&2
      return 1
    fi
    echo "PASS: ${method} ${path}: ${actual} (HTTP ${result:-000})"
  }
  request GET /allowed allow
  request GET /blocked deny
  request POST /allowed deny
else
  CLIENT_POD="${CLIENT_POD:-l7-dns-client}"
  if ! kubectl exec -n "$CLIENT_NS" "$CLIENT_POD" -- sh -c 'command -v dig >/dev/null' >/dev/null 2>&1; then
    echo "DNS case requires dig in the client pod." >&2
    exit 2
  fi
  POLICY="${DIR}/dns-fqdn.yaml"
  kubectl apply -f "$POLICY"
  trap 'kubectl -n np-test-front delete ciliumnetworkpolicies.cilium.io l7-dns-fqdn --ignore-not-found --wait=false >/dev/null 2>&1 || true' EXIT
  sleep "${L7_POLICY_SETTLE_SECONDS:-5}"
  kubectl exec -n "$CLIENT_NS" "$CLIENT_POD" -- sh -c \
    "(command -v dig >/dev/null && dig +time=3 +tries=1 '$DNS_NAME' | grep -Eq 'status: (NOERROR|NXDOMAIN)') || (command -v nslookup >/dev/null && nslookup '$DNS_NAME')" >/dev/null
  echo "PASS: DNS lookup for ${DNS_NAME} received a DNS response."

  denied_name="${L7_DNS_DENY_NAME:-example.net}"
  if kubectl exec -n "$CLIENT_NS" "$CLIENT_POD" -- sh -c \
    "command -v dig >/dev/null && dig +time=2 +tries=1 '$denied_name' | grep -q 'status: NOERROR'" >/dev/null 2>&1; then
    echo "FAIL: DNS lookup for non-permitted ${denied_name} unexpectedly succeeded." >&2
    exit 1
  fi
  echo "PASS: DNS lookup for non-permitted ${denied_name} was not permitted."

  if kubectl exec -n "$CLIENT_NS" "$CLIENT_POD" -- sh -c \
    "command -v curl >/dev/null && curl -fsS --connect-timeout 4 --max-time 8 https://$DNS_NAME/ -o /dev/null" >/dev/null 2>&1; then
    echo "PASS: HTTPS access to ${DNS_NAME} succeeded."
  else
    echo "FAIL: HTTPS access to permitted FQDN ${DNS_NAME} failed." >&2
    exit 1
  fi
fi

# namespace/np-test-db unchanged
# namespace/np-test-front unchanged
# configmap/l7-http-server-config created
# deployment.apps/l7-http-server created
# service/l7-http-server created
# pod/l7-http-client created
# pod/l7-dns-client created
# Waiting for deployment "l7-http-server" rollout to finish: 0 out of 1 new replicas have been updated...
# Waiting for deployment "l7-http-server" rollout to finish: 0 of 1 updated replicas are available...
# deployment "l7-http-server" successfully rolled out
# pod/l7-http-client condition met
# pod/l7-dns-client condition met
# ciliumnetworkpolicy.cilium.io/l7-dns-fqdn created
# PASS: DNS lookup for example.com received a DNS response.
# FAIL: DNS lookup for non-permitted example.net unexpectedly succeeded.


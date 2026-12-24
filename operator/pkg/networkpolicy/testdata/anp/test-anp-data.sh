#!/usr/bin/env bash
# Reconciliation-level smoke tests for the five ClusterNetworkPolicy fixtures.
# Run on a machine with kubectl access to the target Kubernetes cluster.
# The two broad-impact policies require --allow-disruptive.
set -Eeuo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
FIXTURE_DIR="${SCRIPT_DIR}"
NAMESPACE="${DOLPHIN_NAMESPACE:-dolphin}"
CONTROLLER="${DOLPHIN_CONTROLLER:-sts/operator-dolphin}"
AGENT_NAMESPACE="${NODE_AGENT_NAMESPACE:-default}"
AGENT_SELECTOR="${NODE_AGENT_SELECTOR:-app.kubernetes.io/name=node-agent}"
POLL_SECONDS="${POLL_SECONDS:-45}"
ALLOW_DISRUPTIVE=0

if [[ "${1:-}" == "--allow-disruptive" ]]; then
  ALLOW_DISRUPTIVE=1
elif [[ -n "${1:-}" ]]; then
  echo "Usage: $0 [--allow-disruptive]" >&2
  exit 2
fi

for cmd in kubectl grep; do
  command -v "$cmd" >/dev/null 2>&1 || { echo "ERROR: required command not found: $cmd" >&2; exit 2; }
done

for f in tenant_isolate.yaml delegate_to_existing_np.yaml cluster_wide_deny.yaml cluster_wide_allow.yaml cluster_wide_trigger.yaml; do
  [[ -s "${FIXTURE_DIR}/${f}" ]] || { echo "ERROR: missing fixture ${FIXTURE_DIR}/${f}" >&2; exit 2; }
done

CTX="$(kubectl config current-context 2>/dev/null || true)"
[[ -n "$CTX" ]] || { echo "ERROR: kubectl has no active context" >&2; exit 2; }
echo "Kubernetes context: ${CTX}"
echo "Controller: ${NAMESPACE}/${CONTROLLER}"
echo

if ! kubectl get crd clusternetworkpolicies.policy.networking.k8s.io >/dev/null 2>&1; then
  echo "ERROR: ClusterNetworkPolicy CRD is not installed." >&2
  exit 2
fi
if ! kubectl get --raw /apis/policy.networking.k8s.io/v1alpha2 >/dev/null 2>&1; then
  echo "ERROR: policy.networking.k8s.io/v1alpha2 is not served by the API server." >&2
  exit 2
fi
kubectl -n "$NAMESPACE" get "$CONTROLLER" >/dev/null 2>&1 || {
  echo "ERROR: cannot find controller ${NAMESPACE}/${CONTROLLER}" >&2; exit 2;
}

# Avoid deleting or replacing a pre-existing policy with the same fixture name.
for name in tenant-creation-example pub-svc-delegate-example cluster-wide-deny-example cluster-wide-allow-example default; do
  if kubectl get clusternetworkpolicy "$name" >/dev/null 2>&1; then
    echo "ERROR: ClusterNetworkPolicy '$name' already exists. Remove/rename it before running this test." >&2
    exit 2
  fi
done

WORK_DIR="$(mktemp -d)"
cleanup() {
  set +e
  for name in tenant-creation-example pub-svc-delegate-example cluster-wide-deny-example cluster-wide-allow-example default; do
    kubectl delete clusternetworkpolicy "$name" --ignore-not-found --wait=false >/dev/null 2>&1
  done
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT INT TERM

controller_logs() {
  kubectl -n "$NAMESPACE" logs "$CONTROLLER" --since=3m 2>&1 || true
}

wait_for_reconcile() {
  local name="$1" start="$SECONDS" logs
  while (( SECONDS - start < POLL_SECONDS )); do
    logs="$(controller_logs)"
    if grep -Fq "ClusterNetworkPolicy observed in cache" <<<"$logs" && grep -Fq "$name" <<<"$logs"; then
      printf '%s\n' "$logs" >"${WORK_DIR}/${name}.controller.log"
      return 0
    fi
    sleep 2
  done
  echo "ERROR: controller did not log observation of ClusterNetworkPolicy '${name}' within ${POLL_SECONDS}s." >&2
  echo "Recent controller logs:" >&2
  controller_logs | tail -100 >&2
  return 1
}

verify_agent_backend() {
  local pods pod found=0 backend="${NODE_AGENT_BACKEND:-ebpf}"
  pods="$(kubectl -n "$AGENT_NAMESPACE" get pods -l "$AGENT_SELECTOR" -o name 2>/dev/null || true)"
  if [[ -z "$pods" ]]; then
    # Fallback for the chart's generated pod names when no selector is supplied.
    pods="$(kubectl -n "$AGENT_NAMESPACE" get pods -o name | grep 'node-agent' || true)"
  fi
  [[ -n "$pods" ]] || { echo "ERROR: no node-agent pods found in namespace ${AGENT_NAMESPACE}. Set NODE_AGENT_SELECTOR if needed." >&2; return 1; }
  while IFS= read -r pod; do
    [[ -n "$pod" ]] || continue
    case "$backend" in
      nftables)
        if kubectl -n "$AGENT_NAMESPACE" exec "$pod" -c node-agent -- nft list table inet dolphin_np >/dev/null 2>&1; then
          found=1
        else
          echo "ERROR: cannot inspect nft table in ${pod}." >&2
          return 1
        fi
        ;;
      ebpf)
        if kubectl -n "$AGENT_NAMESPACE" exec "$pod" -c node-agent -- sh -c 'test -d /sys/fs/bpf && test -d /sys/fs/bpf/dolphin && find /sys/fs/bpf/dolphin -mindepth 1 -print -quit | grep -q .' ; then
          found=1
        else
          echo "ERROR: eBPF verification requires populated /sys/fs/bpf/dolphin pins in ${pod}; no Dolphin eBPF objects were found." >&2
          return 1
        fi
        ;;
      *) echo "ERROR: unsupported NODE_AGENT_BACKEND=${backend}; expected ebpf or nftables." >&2; return 1 ;;
    esac
  done <<<"$pods"
  (( found == 1 ))
}

run_positive_case() {
  local file="$1" name="$2"
  echo "[RUN] ${file} (${name})"
  kubectl apply -f "${FIXTURE_DIR}/${file}"
  kubectl get clusternetworkpolicy "$name" -o yaml >/dev/null
  wait_for_reconcile "$name"
  verify_agent_backend
  echo "[PASS] ${file}: API accepted, controller observed it, and selected node-agent backend is inspectable."
  kubectl delete -f "${FIXTURE_DIR}/${file}" --wait=true
  echo
}

run_disruptive_case() {
  local file="$1" name="$2"
  echo "[RUN] ${file} (${name}; disruptive opt-in)"
  kubectl apply -f "${FIXTURE_DIR}/${file}"
  kubectl get clusternetworkpolicy "$name" -o yaml >/dev/null
  wait_for_reconcile "$name"
  verify_agent_backend
  echo "[PASS] ${file}: API accepted, controller observed it, and selected node-agent backend is inspectable."
  kubectl delete -f "${FIXTURE_DIR}/${file}" --wait=true
  echo
}

# Non-global / bounded examples first.
run_positive_case cluster_wide_allow.yaml cluster-wide-allow-example
run_positive_case cluster_wide_deny.yaml cluster-wide-deny-example
run_positive_case delegate_to_existing_np.yaml pub-svc-delegate-example

if (( ALLOW_DISRUPTIVE )); then
  echo "WARNING: tenant_isolate.yaml can deny ingress to every namespace labelled tenant." >&2
  echo "[RUN] tenant_isolate.yaml (negative / fail-closed peer case)"
  if kubectl apply -f "${FIXTURE_DIR}/tenant_isolate.yaml" >"${WORK_DIR}/tenant-apply.log" 2>&1; then
    kubectl get clusternetworkpolicy tenant-creation-example -o yaml >/dev/null
    wait_for_reconcile tenant-creation-example
    verify_agent_backend
    echo "[PASS] tenant_isolate.yaml: admitted and observed; inspect controller translation logs for fail-closed handling of the empty peer."
    kubectl delete -f "${FIXTURE_DIR}/tenant_isolate.yaml" --wait=true
  else
    if grep -Eiq 'invalid|validation|required|must be|failed to.*schema' "${WORK_DIR}/tenant-apply.log"; then
      echo "[PASS] tenant_isolate.yaml: API schema rejected the intentionally incomplete peer."
    else
      cat "${WORK_DIR}/tenant-apply.log" >&2
      echo "ERROR: tenant_isolate.yaml failed for a reason other than expected schema validation." >&2
      return 1
    fi
  fi
  echo
  echo "WARNING: cluster_wide_trigger.yaml installs a Baseline deny-ingress policy for ALL namespaces." >&2
  run_disruptive_case cluster_wide_trigger.yaml default
else
  echo "[SKIP] tenant_isolate.yaml: broad tenant selector; rerun with --allow-disruptive to apply."
  echo "[SKIP] cluster_wide_trigger.yaml: cluster-wide Baseline ingress deny; rerun with --allow-disruptive to apply."
fi

echo "Test run completed."
if (( ! ALLOW_DISRUPTIVE )); then
  echo "Three fixtures were applied and removed. Two broad-impact fixtures were skipped; use --allow-disruptive only on a disposable test cluster."
fi

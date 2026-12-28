#!/usr/bin/env bash
#
# test-standard-np.sh
#
# Pure L3/L4 ingress NetworkPolicy integration suite for the Dolphin
# controller + node-agent. Uses PostgreSQL as the protected DB, nginx as
# a frontend workload, and nicolaka/netshoot as test clients.
#
# Service DNS intentionally uses "service.namespace" (no svc.cluster.local).
#
# Usage:
#   chmod +x test-standard-np.sh
#   ./test-standard-np.sh
#
# Optional:
#   NP_DB_NAMESPACE=np-test-db
#   NP_FRONT_NAMESPACE=np-test-front
#   NP_OUT_NAMESPACE=np-test-outsider
#   NP_TIMEOUT=4
#   NP_CLEANUP=1 ./test-standard-np.sh
#
# The script intentionally tests only semantics currently expected to be
# supported by the implementation:
#   - ingress isolation / default deny
#   - namespaceSelector
#   - combined namespaceSelector + podSelector
#   - additive allow rules across multiple NetworkPolicies
#   - numeric TCP port matching
#
# Egress and ipBlock are not exercised as passing cases: the current
# implementation is expected to reject them explicitly.

set -Eeuo pipefail

DB_NS="${NP_DB_NAMESPACE:-np-test-db}"
FRONT_NS="${NP_FRONT_NAMESPACE:-np-test-front}"
OUT_NS="${NP_OUT_NAMESPACE:-np-test-outsider}"
TIMEOUT="${NP_TIMEOUT:-4}"
NETSHOOT_IMAGE="${NETSHOOT_IMAGE:-nicolaka/netshoot:latest}"
POSTGRES_IMAGE="${POSTGRES_IMAGE:-postgres:16-alpine}"
NGINX_IMAGE="${NGINX_IMAGE:-nginx:1.27-alpine}"

PASS=0
FAIL=0

log()  { printf '\n[%s] %s\n' "$(date +'%H:%M:%S')" "$*"; }
pass() { PASS=$((PASS + 1)); printf '  PASS: %s\n' "$*"; }
fail() { FAIL=$((FAIL + 1)); printf '  FAIL: %s\n' "$*" >&2; }
die()  { echo "ERROR: $*" >&2; exit 1; }

command -v kubectl >/dev/null 2>&1 || die "kubectl is required"
kubectl cluster-info >/dev/null 2>&1 || die "cannot access Kubernetes cluster"

cleanup() {
  [[ "${NP_CLEANUP:-0}" == "1" ]] || return 0
  log "Cleaning up test namespaces"
  kubectl delete namespace "$DB_NS" "$FRONT_NS" "$OUT_NS" --ignore-not-found
}
trap cleanup EXIT

apply_base() {
  log "Creating namespaces and workloads"

  kubectl create namespace "$DB_NS" --dry-run=client -o yaml | kubectl apply -f -
  kubectl create namespace "$FRONT_NS" --dry-run=client -o yaml | kubectl apply -f -
  kubectl create namespace "$OUT_NS" --dry-run=client -o yaml | kubectl apply -f -

  kubectl label namespace "$FRONT_NS" np-test-role=frontend --overwrite
  kubectl label namespace "$OUT_NS" np-test-role=outsider --overwrite

  kubectl -n "$DB_NS" apply -f - <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: postgres
spec:
  replicas: 1
  selector:
    matchLabels:
      app: postgres
      role: db
  template:
    metadata:
      labels:
        app: postgres
        role: db
    spec:
      containers:
      - name: postgres
        image: ${POSTGRES_IMAGE}
        imagePullPolicy: IfNotPresent
        env:
        - name: POSTGRES_DB
          value: np_test
        - name: POSTGRES_USER
          value: np_test
        - name: POSTGRES_PASSWORD
          value: np_test_password
        ports:
        - name: postgres
          containerPort: 5432
          protocol: TCP
        readinessProbe:
          exec:
            command: ["sh", "-c", "pg_isready -U np_test -d np_test"]
          initialDelaySeconds: 5
          periodSeconds: 3
---
apiVersion: v1
kind: Service
metadata:
  name: postgres
spec:
  selector:
    app: postgres
    role: db
  ports:
  - name: postgres
    port: 5432
    targetPort: 5432
    protocol: TCP
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: db-http-probe
spec:
  replicas: 1
  selector:
    matchLabels:
      app: db-http-probe
      role: db
  template:
    metadata:
      labels:
        app: db-http-probe
        role: db
    spec:
      containers:
      - name: nginx
        image: ${NGINX_IMAGE}
        imagePullPolicy: IfNotPresent
        ports:
        - name: http
          containerPort: 80
          protocol: TCP
---
apiVersion: v1
kind: Service
metadata:
  name: db-http
spec:
  selector:
    app: db-http-probe
    role: db
  ports:
  - name: http
    port: 80
    targetPort: 80
    protocol: TCP
EOF

  kubectl -n "$FRONT_NS" apply -f - <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: nginx
spec:
  replicas: 1
  selector:
    matchLabels:
      app: nginx
      role: frontend
  template:
    metadata:
      labels:
        app: nginx
        role: frontend
    spec:
      containers:
      - name: nginx
        image: ${NGINX_IMAGE}
        imagePullPolicy: IfNotPresent
        ports:
        - name: http
          containerPort: 80
          protocol: TCP
---
apiVersion: v1
kind: Service
metadata:
  name: nginx
spec:
  selector:
    app: nginx
    role: frontend
  ports:
  - name: http
    port: 80
    targetPort: 80
    protocol: TCP
---
apiVersion: v1
kind: Pod
metadata:
  name: np-client
  labels:
    role: approved-client
    app: np-client
spec:
  restartPolicy: Always
  containers:
  - name: netshoot
    image: ${NETSHOOT_IMAGE}
    imagePullPolicy: IfNotPresent
    command: ["sh", "-c", "sleep infinity"]
EOF

  kubectl -n "$OUT_NS" apply -f - <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: np-client-approved
  labels:
    role: approved-client
    app: np-client
spec:
  restartPolicy: Always
  containers:
  - name: netshoot
    image: ${NETSHOOT_IMAGE}
    imagePullPolicy: IfNotPresent
    command: ["sh", "-c", "sleep infinity"]
---
apiVersion: v1
kind: Pod
metadata:
  name: np-client-unapproved
  labels:
    role: unapproved-client
    app: np-client-unapproved
spec:
  restartPolicy: Always
  containers:
  - name: netshoot
    image: ${NETSHOOT_IMAGE}
    imagePullPolicy: IfNotPresent
    command: ["sh", "-c", "sleep infinity"]
EOF

  kubectl -n "$DB_NS" rollout status deployment/postgres --timeout=180s
  kubectl -n "$DB_NS" rollout status deployment/db-http-probe --timeout=180s
  kubectl -n "$FRONT_NS" rollout status deployment/nginx --timeout=180s
  kubectl -n "$FRONT_NS" wait --for=condition=Ready pod/np-client --timeout=180s
  kubectl -n "$OUT_NS" wait --for=condition=Ready pod/np-client-approved --timeout=180s
  kubectl -n "$OUT_NS" wait --for=condition=Ready pod/np-client-unapproved --timeout=180s

  log "Workload placement"
  kubectl get pods -n "$DB_NS" -o wide
  kubectl get pods -n "$FRONT_NS" -o wide
  kubectl get pods -n "$OUT_NS" -o wide
}

connect_from() {
  local ns="$1" pod="$2"
  kubectl exec -n "$ns" "$pod" -- \
    nc -z -w "$TIMEOUT" "postgres.${DB_NS}" 5432 >/dev/null 2>&1
}

expect_connect() {
  local description="$1" ns="$2" pod="$3" expected="$4"
  if connect_from "$ns" "$pod"; then
    actual=allow
  else
    actual=deny
  fi
  if [[ "$actual" == "$expected" ]]; then
    pass "$description (expected=$expected, actual=$actual)"
  else
    fail "$description (expected=$expected, actual=$actual)"
  fi
}

apply_policy() {
  kubectl -n "$DB_NS" apply -f -
  # Allow controller + node-agent time to receive and apply the snapshot.
  sleep 3
}

delete_policy() {
  kubectl -n "$DB_NS" delete networkpolicy "$1" --ignore-not-found
  sleep 3
}

main() {
  apply_base

  log "Test 1: baseline connectivity before ingress isolation"
  expect_connect "frontend namespace can reach PostgreSQL before policy" \
    "$FRONT_NS" np-client allow
  expect_connect "outsider namespace can reach PostgreSQL before policy" \
    "$OUT_NS" np-client-approved allow

  log "Test 2: default-deny ingress selects PostgreSQL only"
  apply_policy <<EOF
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: db-default-deny-ingress
spec:
  podSelector:
    matchLabels:
      app: postgres
  policyTypes:
  - Ingress
EOF
  expect_connect "frontend blocked by default-deny ingress" \
    "$FRONT_NS" np-client deny
  expect_connect "outsider blocked by default-deny ingress" \
    "$OUT_NS" np-client-approved deny

  log "Test 3: namespaceSelector + TCP/5432 allow"
  apply_policy <<EOF
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: allow-frontend-namespace-to-db
spec:
  podSelector:
    matchLabels:
      role: db
  policyTypes:
  - Ingress
  ingress:
  - from:
    - namespaceSelector:
        matchLabels:
          np-test-role: frontend
    ports:
    - protocol: TCP
      port: 5432
EOF
  expect_connect "frontend namespace allowed to PostgreSQL TCP/5432" \
    "$FRONT_NS" np-client allow
  expect_connect "outsider remains blocked" \
    "$OUT_NS" np-client-approved deny

  log "Test 4: additive policy with combined namespaceSelector + podSelector"
  apply_policy <<EOF
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: allow-approved-outsider-pod-to-db
spec:
  podSelector:
    matchLabels:
      role: db
  policyTypes:
  - Ingress
  ingress:
  - from:
    - namespaceSelector:
        matchLabels:
          np-test-role: outsider
      podSelector:
        matchLabels:
          role: approved-client
    ports:
    - protocol: TCP
      port: 5432
EOF
  expect_connect "frontend remains allowed by first policy" \
    "$FRONT_NS" np-client allow
  expect_connect "approved outsider pod allowed by second policy" \
    "$OUT_NS" np-client-approved allow
  expect_connect "unapproved outsider pod remains blocked" \
    "$OUT_NS" np-client-unapproved deny

  log "Test 5: deleting the additive policy removes only its allowance"
  delete_policy allow-approved-outsider-pod-to-db
  expect_connect "frontend allowance remains after second policy deletion" \
    "$FRONT_NS" np-client allow
  expect_connect "approved outsider is blocked after second policy deletion" \
    "$OUT_NS" np-client-approved deny

  log "Test 6: deleting the remaining allow policy restores default deny"
  delete_policy allow-frontend-namespace-to-db
  expect_connect "frontend blocked after allow policy deletion" \
    "$FRONT_NS" np-client deny
  expect_connect "outsider remains blocked" \
    "$OUT_NS" np-client-approved deny

  log "Test 7: deleting all policies removes ingress isolation"
  delete_policy db-default-deny-ingress
  expect_connect "frontend can reach PostgreSQL after policy deletion" \
    "$FRONT_NS" np-client allow
  expect_connect "outsider can reach PostgreSQL after policy deletion" \
    "$OUT_NS" np-client-approved allow

  echo
  echo "============================================================"
  echo "NetworkPolicy integration results: PASS=${PASS} FAIL=${FAIL}"
  echo "============================================================"

  if (( FAIL > 0 )); then
    echo "Some checks failed. Inspect controller and node-agent logs."
    exit 1
  fi

  echo "All supported ingress NetworkPolicy tests passed."
  echo
  echo "Not covered as passing tests (expected unsupported by current implementation):"
  echo "  - egress policy enforcement"
  echo "  - ipBlock / except"
  echo "  - named ports"
  echo "  - SCTP"
  echo "  - IPv6 pod traffic (validate separately)"
  echo
  echo "Controller/agent should reject unsupported policy forms explicitly."
}

main "$@"

# [20:19:43] Creating namespaces and workloads
# namespace/np-test-db unchanged
# namespace/np-test-front unchanged
# namespace/np-test-outsider unchanged
# namespace/np-test-front not labeled
# namespace/np-test-outsider not labeled
# deployment.apps/postgres unchanged
# service/postgres unchanged
# deployment.apps/db-http-probe unchanged
# service/db-http unchanged
# deployment.apps/nginx unchanged
# service/nginx unchanged
# pod/np-client configured
# pod/np-client-approved configured
# pod/np-client-unapproved configured
# deployment "postgres" successfully rolled out
# deployment "db-http-probe" successfully rolled out
# deployment "nginx" successfully rolled out
# pod/np-client condition met
# pod/np-client-approved condition met
# pod/np-client-unapproved condition met

# [20:19:44] Workload placement
# NAME                            READY   STATUS    RESTARTS   AGE   IP            NODE   NOMINATED NODE   READINESS GATES
# db-http-probe-7fdf65748-zmphc   1/1     Running   0          47m   10.244.1.21   dp     <none>           <none>
# postgres-5846dd755d-qpclq       1/1     Running   0          47m   10.244.1.20   dp     <none>           <none>
# NAME                     READY   STATUS    RESTARTS   AGE     IP            NODE   NOMINATED NODE   READINESS GATES
# nginx-7f4cbdb748-r6x27   1/1     Running   0          47m     10.244.1.22   dp     <none>           <none>
# np-client                1/1     Running   0          7m25s   10.244.1.26   dp     <none>           <none>
# NAME                   READY   STATUS    RESTARTS   AGE     IP            NODE   NOMINATED NODE   READINESS GATES
# np-client-approved     1/1     Running   0          7m25s   10.244.1.27   dp     <none>           <none>
# np-client-unapproved   1/1     Running   0          7m25s   10.244.1.28   dp     <none>           <none>

# [20:19:44] Test 1: baseline connectivity before ingress isolation
#   PASS: frontend namespace can reach PostgreSQL before policy (expected=allow, actual=allow)
#   PASS: outsider namespace can reach PostgreSQL before policy (expected=allow, actual=allow)

# [20:19:45] Test 2: default-deny ingress selects PostgreSQL only
# networkpolicy.networking.k8s.io/db-default-deny-ingress created
#   PASS: frontend blocked by default-deny ingress (expected=deny, actual=deny)
#   PASS: outsider blocked by default-deny ingress (expected=deny, actual=deny)

# [20:19:56] Test 3: namespaceSelector + TCP/5432 allow
# networkpolicy.networking.k8s.io/allow-frontend-namespace-to-db created
#   PASS: frontend namespace allowed to PostgreSQL TCP/5432 (expected=allow, actual=allow)
#   PASS: outsider remains blocked (expected=deny, actual=deny)

# [20:20:03] Test 4: additive policy with combined namespaceSelector + podSelector
# networkpolicy.networking.k8s.io/allow-approved-outsider-pod-to-db created
#   PASS: frontend remains allowed by first policy (expected=allow, actual=allow)
#   PASS: approved outsider pod allowed by second policy (expected=allow, actual=allow)
#   PASS: unapproved outsider pod remains blocked (expected=deny, actual=deny)

# [20:20:10] Test 5: deleting the additive policy removes only its allowance
# networkpolicy.networking.k8s.io "allow-approved-outsider-pod-to-db" deleted from np-test-db namespace
#   PASS: frontend allowance remains after second policy deletion (expected=allow, actual=allow)
#   PASS: approved outsider is blocked after second policy deletion (expected=deny, actual=deny)

# [20:20:18] Test 6: deleting the remaining allow policy restores default deny
# networkpolicy.networking.k8s.io "allow-frontend-namespace-to-db" deleted from np-test-db namespace
#   PASS: frontend blocked after allow policy deletion (expected=deny, actual=deny)
#   PASS: outsider remains blocked (expected=deny, actual=deny)

# [20:20:29] Test 7: deleting all policies removes ingress isolation
# networkpolicy.networking.k8s.io "db-default-deny-ingress" deleted from np-test-db namespace
#   PASS: frontend can reach PostgreSQL after policy deletion (expected=allow, actual=allow)
#   PASS: outsider can reach PostgreSQL after policy deletion (expected=allow, actual=allow)

# ============================================================
# NetworkPolicy integration results: PASS=15 FAIL=0
# ============================================================
# All supported ingress NetworkPolicy tests passed.

# Not covered as passing tests (expected unsupported by current implementation):
#   - egress policy enforcement
#   - ipBlock / except
#   - named ports
#   - SCTP
#   - IPv6 pod traffic (validate separately)

# Controller/agent should reject unsupported policy forms explicitly.



# vagrant@cp:~/controllerPoweredByDI$ kubectl -n default exec dolphin-node-agent-wnh4s -c node-agent -- /bin/sh -c printenv
# ENVOY_ADMIN_ADDRESS=http://127.0.0.1:9901
# CONTROLLER_ADDRESS=dolphin-operator.dolphin:50051
# NFT_BINARY=nft
# KUBERNETES_SERVICE_PORT=443
# KUBERNETES_PORT=tcp://10.96.0.1:443
# HOSTNAME=dp
# EBPF_PIN_PATH=/sys/fs/bpf/dolphin
# SHLVL=1
# HOME=/root
# NODE_AGENT_BACKEND=ebpf
# NODE_NAME=dp
# NFTABLES_DRY_RUN=false
# KUBERNETES_PORT_443_TCP_ADDR=10.96.0.1
# PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
# KUBERNETES_PORT_443_TCP_PORT=443
# KUBERNETES_PORT_443_TCP_PROTO=tcp
# KUBERNETES_SERVICE_PORT_HTTPS=443
# KUBERNETES_PORT_443_TCP=tcp://10.96.0.1:443
# KUBERNETES_SERVICE_HOST=10.96.0.1
# PWD=/
# vagrant@cp:~/controllerPoweredByDI$ ./operator/pkg/networkpolicy/testdata/standardnp/test-standard-np.sh 

# [22:13:01] Creating namespaces and workloads
# namespace/np-test-db unchanged
# namespace/np-test-front unchanged
# namespace/np-test-outsider unchanged
# namespace/np-test-front not labeled
# namespace/np-test-outsider not labeled
# deployment.apps/postgres unchanged
# service/postgres unchanged
# deployment.apps/db-http-probe unchanged
# service/db-http unchanged
# deployment.apps/nginx unchanged
# service/nginx unchanged
# pod/np-client unchanged
# pod/np-client-approved unchanged
# pod/np-client-unapproved unchanged
# deployment "postgres" successfully rolled out
# deployment "db-http-probe" successfully rolled out
# deployment "nginx" successfully rolled out
# pod/np-client condition met
# pod/np-client-approved condition met
# pod/np-client-unapproved condition met

# [22:13:02] Workload placement
# NAME                            READY   STATUS    RESTARTS   AGE    IP            NODE   NOMINATED NODE   READINESS GATES
# db-http-probe-7fdf65748-dmrqh   1/1     Running   0          4h5m   10.244.1.40   dp     <none>           <none>
# np-client                       1/1     Running   0          114m   10.244.1.47   dp     <none>           <none>
# postgres-5846dd755d-zsrlb       1/1     Running   0          4h5m   10.244.1.41   dp     <none>           <none>
# NAME                     READY   STATUS    RESTARTS   AGE    IP            NODE   NOMINATED NODE   READINESS GATES
# nginx-7f4cbdb748-hwvrg   1/1     Running   0          4h5m   10.244.1.43   dp     <none>           <none>
# np-client                1/1     Running   0          4h5m   10.244.1.42   dp     <none>           <none>
# NAME                   READY   STATUS    RESTARTS   AGE    IP            NODE   NOMINATED NODE   READINESS GATES
# np-client-approved     1/1     Running   0          4h5m   10.244.1.45   dp     <none>           <none>
# np-client-unapproved   1/1     Running   0          4h5m   10.244.1.44   dp     <none>           <none>

# [22:13:02] Test 1: baseline connectivity before ingress isolation
#   PASS: frontend namespace can reach PostgreSQL before policy (expected=allow, actual=allow)
#   PASS: outsider namespace can reach PostgreSQL before policy (expected=allow, actual=allow)

# [22:13:02] Test 2: default-deny ingress selects PostgreSQL only
# networkpolicy.networking.k8s.io/db-default-deny-ingress created
#   PASS: frontend blocked by default-deny ingress (expected=deny, actual=deny)
#   PASS: outsider blocked by default-deny ingress (expected=deny, actual=deny)

# [22:13:14] Test 3: namespaceSelector + TCP/5432 allow
# networkpolicy.networking.k8s.io/allow-frontend-namespace-to-db created
#   PASS: frontend namespace allowed to PostgreSQL TCP/5432 (expected=allow, actual=allow)
#   PASS: outsider remains blocked (expected=deny, actual=deny)

# [22:13:21] Test 4: additive policy with combined namespaceSelector + podSelector
# networkpolicy.networking.k8s.io/allow-approved-outsider-pod-to-db created
#   PASS: frontend remains allowed by first policy (expected=allow, actual=allow)
#   PASS: approved outsider pod allowed by second policy (expected=allow, actual=allow)
#   PASS: unapproved outsider pod remains blocked (expected=deny, actual=deny)

# [22:13:28] Test 5: deleting the additive policy removes only its allowance
# networkpolicy.networking.k8s.io "allow-approved-outsider-pod-to-db" deleted from np-test-db namespace
#   PASS: frontend allowance remains after second policy deletion (expected=allow, actual=allow)
#   PASS: approved outsider is blocked after second policy deletion (expected=deny, actual=deny)

# [22:13:35] Test 6: deleting the remaining allow policy restores default deny
# networkpolicy.networking.k8s.io "allow-frontend-namespace-to-db" deleted from np-test-db namespace
#   PASS: frontend blocked after allow policy deletion (expected=deny, actual=deny)
#   PASS: outsider remains blocked (expected=deny, actual=deny)

# [22:13:47] Test 7: deleting all policies removes ingress isolation
# networkpolicy.networking.k8s.io "db-default-deny-ingress" deleted from np-test-db namespace
#   PASS: frontend can reach PostgreSQL after policy deletion (expected=allow, actual=allow)
#   PASS: outsider can reach PostgreSQL after policy deletion (expected=allow, actual=allow)

# ============================================================
# NetworkPolicy integration results: PASS=15 FAIL=0
# ============================================================
# All supported ingress NetworkPolicy tests passed.

# Not covered as passing tests (expected unsupported by current implementation):
#   - egress policy enforcement
#   - ipBlock / except
#   - named ports
#   - SCTP
#   - IPv6 pod traffic (validate separately)

# Controller/agent should reject unsupported policy forms explicitly.

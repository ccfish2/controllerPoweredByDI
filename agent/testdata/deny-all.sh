export NS=np-enforcement-dev
export NSTEST=np-enforcement-test
kubectl create ns $NS
kubectl create ns $NSTEST

kubectl -n $NS create deployment nginx --image=nginx:alpine
kubectl -n $NS expose deployment nginx --port=80 --type=ClusterIP
kubectl -n $NS wait --for=condition=Available deployment/nginx --timeout=60s

kubectl -n $NSTEST run netshoot --image=nicolaka/netshoot --command -- sleep infinity
kubectl -n $NSTEST wait --for=condition=Ready pod/netshoot --timeout=60s

URL=http://nginx.${NS}.svc.cluster.local

# Baseline: expect 200
kubectl -n $NSTEST exec netshoot -- curl -sS -m 5 -o /dev/null -w "%{http_code}\n" $URL

# Apply policy in the SERVER namespace
kubectl -n $NS apply -f - <<EOF
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: default-deny-ingress
spec:
  podSelector: {}
  policyTypes:
  - Ingress
EOF

# Test: expect timeout (exit 28, code 000)
kubectl -n $NSTEST exec netshoot -- curl -sS -m 5 -o /dev/null -w "%{http_code}\n" $URL

#
kubectl -n $NS apply -f - <<EOF
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: allow-from-test-ns
spec:
  podSelector:
    matchLabels:
      app: nginx
  policyTypes:
  - Ingress
  ingress:
  - from:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: np-enforcement-test
    ports:
    - port: 80
EOF
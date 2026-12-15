#!/usr/bin/env bash
set -Eeuo pipefail
echo "===== Vagrant status ====="
vagrant status
for vm in cp dp; do
  echo
  echo "===== ${vm}: interface/IP/route/MAC ====="
  vagrant ssh "${vm}" -c '
    hostname
    ip -br link
    ip -br -4 addr
    ip route
    printf "\neth1 MAC: "
    cat /sys/class/net/eth1/address
  '
done
echo
echo "===== CP: Kubernetes and Flannel ====="
vagrant ssh cp -c '
  sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf get nodes -o wide
  sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf get pods -n kube-flannel -o wide
  sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf get pods -A
  sudo crictl info >/dev/null && echo "containerd CRI: OK"
'
echo
echo "===== CP: API certificate SANs ====="
vagrant ssh cp -c \
  "sudo openssl x509 -in /etc/kubernetes/pki/apiserver.crt -noout -ext subjectAltName"

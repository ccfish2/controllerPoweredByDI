#!/usr/bin/env bash
# Read-only audit: run on the Mac from the directory containing the Vagrantfile.
set -u
for vm in cp dp; do
  echo
  echo "================ $vm: Kubernetes/CNI residue audit ================"
  if ! vagrant status "$vm" 2>/dev/null | grep -q running; then
    echo "$vm is not running; skipping."
    continue
  fi
  vagrant ssh "$vm" -c 'sudo bash -s' <<'GUEST'
set +e
echo "--- Installed Kubernetes/CNI-related packages ---"
dpkg -l | awk '/^(ii|rc)/ && tolower($0) ~ /(kubelet|kubeadm|kubectl|kubernetes-cni|containernetworking|cilium|flannel|calico|weave)/ {print}'
echo "--- Relevant directories ---"
for p in /etc/kubernetes /var/lib/etcd /var/lib/kubelet /etc/cni/net.d \
         /opt/cni/bin /var/lib/cni /etc/cilium /var/lib/cilium \
         /run/flannel /var/lib/containerd; do
  if [ -e "$p" ]; then
    ls -ld "$p"
    find "$p" -maxdepth 2 -mindepth 1 -printf '  %p\n' 2>/dev/null | head -60
  fi
done
echo "--- Services ---"
systemctl --no-pager --full status kubelet containerd 2>&1 | head -80
echo "--- CNI-related links ---"
ip -o link show | grep -Ei 'cni|flannel|cilium|vxlan|wireguard|tunl' || true
echo "--- CNI-related routes ---"
ip route show table all | grep -Ei 'cni|flannel|cilium|10\\.' || true
echo "--- CNI-related processes ---"
ps aux | grep -Ei '[c]ilium|[f]lannel|[k]ubelet|[k]ube-proxy' || true
echo "--- Kubernetes/CNI mounts ---"
mount | grep -Ei 'kubelet|cni|cilium' || true
echo "--- Network addresses ---"
ip -br -4 addr
ip route
GUEST
done

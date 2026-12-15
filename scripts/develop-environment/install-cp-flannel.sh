#!/usr/bin/env bash
# Kubernetes control plane + Flannel on Ubuntu ARM64 / Vagrant VMware Fusion.
# Run from Vagrant provisioning as root. Fresh-lab lifecycle is handled on the Mac
# by clean-lab.sh. If cgroup v2 must be enabled, this script schedules one reboot
# and exits; run `vagrant provision cp` again after the VM has rebooted.
set -Eeuo pipefail
export DEBIAN_FRONTEND=noninteractive

K8S_VERSION="1.35.2"
K8S_REPO_MINOR="v1.35"
NODE_NAME="cp"
NODE_IP="192.168.56.101"
PRIVATE_IFACE="eth1"
NAT_IFACE="eth0"
POD_CIDR="10.244.0.0/16"
CRI_SOCKET="unix:///run/containerd/containerd.sock"
HELM_VERSION="v3.18.1"
CGROUP_REBOOT_MARKER="/var/lib/k8s-lab/cgroup-v2-reboot-requested"

log() { echo "[$(date '+%F %T')] $*"; }
fail() { echo "ERROR: $*" >&2; exit 1; }

[[ "$(id -u)" -eq 0 ]] || fail "Run as root."
[[ "$(dpkg --print-architecture)" == "arm64" ]] || fail "Expected arm64 guest."

# Refuse to install over pre-existing Kubernetes/CNI state. This script is
# intended for a newly-created VM; use clean-lab.sh on the Mac for a fresh lab.
residue=()
for path in /etc/kubernetes /var/lib/etcd /var/lib/kubelet /etc/cni/net.d \
            /opt/cni/bin /var/lib/cni /etc/cilium /var/lib/cilium; do
  [[ -e "${path}" ]] && residue+=("${path}")
done
for pkg in kubelet kubeadm kubectl kubernetes-cni; do
  status="$(dpkg-query -W -f='${db:Status-Status}' "${pkg}" 2>/dev/null || true)"
  [[ "${status}" == "installed" ]] && residue+=("package:${pkg}")
done
if ((${#residue[@]})); then
  printf 'Detected previous Kubernetes/CNI artifacts:\n' >&2
  printf '  %s\n' "${residue[@]}" >&2
  fail "Refusing to install over existing state. Recreate the lab with ./clean-lab.sh --destroy, or inspect and clean manually."
fi

# Kubernetes 1.35 requires cgroup v2 unless the kubelet is explicitly configured
# to permit cgroup v1. Prefer enabling the unified hierarchy at boot.
cgroup_fs="$(stat -fc %T /sys/fs/cgroup 2>/dev/null || true)"
if [[ "${cgroup_fs}" != "cgroup2fs" ]]; then
  log "cgroup v2 is not active (detected: ${cgroup_fs:-unknown}); configuring GRUB."
  [[ -f /etc/default/grub ]] || fail "Cannot configure cgroup v2: /etc/default/grub is missing."
  command -v update-grub >/dev/null 2>&1 || fail "Cannot configure cgroup v2: update-grub is unavailable."

  if [[ -e "${CGROUP_REBOOT_MARKER}" ]]; then
    log "A cgroup-v2 reboot was already requested, but cgroup v2 is still not active."
    log "Boot command line: $(cat /proc/cmdline)"
    fail "cgroup v2 did not become active after reboot. Check GRUB/VM boot settings; refusing to install Kubernetes."
  fi

  # Add both parameters without duplicating them. cgroup_no_v1=all prevents
  # controllers from remaining mounted in the legacy hierarchy.
  if ! grep -Eq '^GRUB_CMDLINE_LINUX_DEFAULT=.*systemd\.unified_cgroup_hierarchy=1([[:space:]\"]|$)' /etc/default/grub; then
    sed -i -E 's/^(GRUB_CMDLINE_LINUX_DEFAULT="[^"]*)"$/\1 systemd.unified_cgroup_hierarchy=1"/' /etc/default/grub
  fi
  if ! grep -Eq '^GRUB_CMDLINE_LINUX_DEFAULT=.*cgroup_no_v1=all' /etc/default/grub; then
    sed -i -E 's/^(GRUB_CMDLINE_LINUX_DEFAULT="[^"]*)"$/\1 cgroup_no_v1=all"/' /etc/default/grub
  fi
  update-grub
  install -d -m 0755 "$(dirname "${CGROUP_REBOOT_MARKER}")"
  date -Is >"${CGROUP_REBOOT_MARKER}"

  log "cgroup v2 boot parameters are configured. Scheduling reboot in 15 seconds."
  log "After the VM returns, run: vagrant provision cp"
  systemd-run --unit=k8s-cgroup-v2-reboot --on-active=15s /bin/systemctl reboot
  exit 0
fi

log "cgroup v2 verified: $(stat -fc %T /sys/fs/cgroup)"
rm -f "${CGROUP_REBOOT_MARKER}"

log "Waiting for ${PRIVATE_IFACE} to own ${NODE_IP}/24..."
network_ok=0
for attempt in $(seq 1 60); do
  if ip -o -4 addr show dev "${PRIVATE_IFACE}" 2>/dev/null \
      | awk '{print $4}' | grep -Fxq "${NODE_IP}/24"; then
    network_ok=1
    break
  fi
  sleep 2
done
[[ "${network_ok}" -eq 1 ]] || {
  ip -br -4 addr >&2 || true
  ip route >&2 || true
  fail "${PRIVATE_IFACE} does not own ${NODE_IP}/24."
}
ip route show default | grep -Eq "dev ${NAT_IFACE}([[:space:]]|$)" || {
  ip -br -4 addr >&2 || true
  ip route >&2 || true
  fail "Expected default NAT route through ${NAT_IFACE}."
}
log "Network preflight passed:"
ip -br -4 addr
ip route

log "Disabling swap..."
swapoff -a
if grep -Eq '^[^#].*[[:space:]]swap[[:space:]]' /etc/fstab; then
  sed -i -E '/^[^#].*[[:space:]]swap[[:space:]]/s/^/# disabled for Kubernetes: /' /etc/fstab
fi

log "Configuring kernel modules and sysctl..."
cat >/etc/modules-load.d/kubernetes.conf <<'MODULES'
overlay
br_netfilter
MODULES
modprobe overlay
modprobe br_netfilter
cat >/etc/sysctl.d/99-kubernetes-cri.conf <<'SYSCTL'
net.bridge.bridge-nf-call-iptables = 1
net.bridge.bridge-nf-call-ip6tables = 1
net.ipv4.ip_forward = 1
SYSCTL
sysctl --system

log "Installing prerequisites and containerd..."
apt-get update
apt-get install -y ca-certificates curl gnupg apt-transport-https socat
install -d -m 0755 /etc/apt/keyrings
curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
chmod a+r /etc/apt/keyrings/docker.asc
. /etc/os-release
printf 'deb [arch=%s signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu %s stable\n' \
  "$(dpkg --print-architecture)" "${UBUNTU_CODENAME:-$VERSION_CODENAME}" \
  >/etc/apt/sources.list.d/docker.list
apt-get update
apt-get install -y containerd.io

mkdir -p /etc/containerd
containerd config default >/etc/containerd/config.toml
# Use systemd as the cgroup driver and ensure the CRI plugin is not disabled.
sed -i 's/SystemdCgroup = false/SystemdCgroup = true/g' /etc/containerd/config.toml
if grep -Eq '^disabled_plugins[[:space:]]*=.*"cri"' /etc/containerd/config.toml; then
  fail "containerd CRI plugin is disabled in /etc/containerd/config.toml."
fi
systemctl enable containerd
systemctl restart containerd

log "Waiting for containerd CRI plugin..."
cri_ok=0
for attempt in $(seq 1 30); do
  if ctr plugins ls 2>/dev/null | awk '$1 == "io.containerd.grpc.v1" && $2 == "cri" && $NF == "ok" { found=1 } END { exit !found }'; then
    cri_ok=1
    break
  fi
  sleep 2
done
[[ "${cri_ok}" -eq 1 ]] || {
  systemctl --no-pager --full status containerd >&2 || true
  ctr plugins ls >&2 || true
  fail "containerd CRI plugin did not reach status 'ok'."
}

log "Installing Kubernetes ${K8S_VERSION}..."
curl -fsSL "https://pkgs.k8s.io/core:/stable:/${K8S_REPO_MINOR}/deb/Release.key" \
  | gpg --dearmor --yes -o /etc/apt/keyrings/kubernetes-apt-keyring.gpg
chmod 0644 /etc/apt/keyrings/kubernetes-apt-keyring.gpg
cat >/etc/apt/sources.list.d/kubernetes.list <<REPO
deb [signed-by=/etc/apt/keyrings/kubernetes-apt-keyring.gpg] https://pkgs.k8s.io/core:/stable:/${K8S_REPO_MINOR}/deb/ /
REPO
apt-get update
apt-get install -y \
  "kubelet=${K8S_VERSION}-1.1" \
  "kubeadm=${K8S_VERSION}-1.1" \
  "kubectl=${K8S_VERSION}-1.1" \
  cri-tools
apt-mark hold kubelet kubeadm kubectl
systemctl enable kubelet

workdir="$(mktemp -d)"
trap 'rm -rf "${workdir}"' EXIT
log "Using the crictl version packaged with Kubernetes ${K8S_VERSION}..."
[[ -x /usr/bin/crictl ]] || fail "crictl was not installed with cri-tools."
/usr/bin/crictl --version
cat >/etc/crictl.yaml <<CRI
runtime-endpoint: ${CRI_SOCKET}
image-endpoint: ${CRI_SOCKET}
timeout: 10
debug: false
CRI

log "Validating CRI connectivity before kubeadm..."
if ! /usr/bin/crictl info >/dev/null; then
  systemctl --no-pager --full status containerd >&2 || true
  ctr plugins ls >&2 || true
  fail "crictl cannot connect to containerd CRI at ${CRI_SOCKET}. kubeadm will not be run."
fi

log "Installing ARM64 Helm ${HELM_VERSION}..."
curl -fsSL "https://get.helm.sh/helm-${HELM_VERSION}-linux-arm64.tar.gz" -o "${workdir}/helm.tgz"
mkdir -p "${workdir}/helm"
tar -xzf "${workdir}/helm.tgz" -C "${workdir}/helm"
install -m 0755 "${workdir}/helm/linux-arm64/helm" /usr/local/bin/helm

cat >/root/kubeadm-config.yaml <<KUBEADM
apiVersion: kubeadm.k8s.io/v1beta4
kind: InitConfiguration
localAPIEndpoint:
  advertiseAddress: "${NODE_IP}"
  bindPort: 6443
nodeRegistration:
  name: "${NODE_NAME}"
  criSocket: "${CRI_SOCKET}"
  kubeletExtraArgs:
    - name: node-ip
      value: "${NODE_IP}"
---
apiVersion: kubeadm.k8s.io/v1beta4
kind: ClusterConfiguration
kubernetesVersion: "v${K8S_VERSION}"
controlPlaneEndpoint: "${NODE_IP}:6443"
apiServer:
  certSANs:
    - "${NODE_IP}"
    - "${NODE_NAME}"
networking:
  podSubnet: "${POD_CIDR}"
KUBEADM

log "Final preflight: cgroup v2 + containerd CRI..."
[[ "$(stat -fc %T /sys/fs/cgroup)" == "cgroup2fs" ]] || fail "cgroup v2 is not active."
/usr/bin/crictl info >/dev/null || fail "containerd CRI is not responding."

log "Initializing Kubernetes control plane..."
kubeadm init --config=/root/kubeadm-config.yaml
[[ -s /etc/kubernetes/admin.conf ]] || fail "admin.conf was not created."
export KUBECONFIG=/etc/kubernetes/admin.conf
if id vagrant >/dev/null 2>&1; then
  install -d -m 0700 -o vagrant -g vagrant /home/vagrant/.kube
  install -m 0600 -o vagrant -g vagrant /etc/kubernetes/admin.conf /home/vagrant/.kube/config
fi

log "Installing Flannel with Pod CIDR ${POD_CIDR}..."
kubectl create namespace kube-flannel --dry-run=client -o yaml | kubectl apply -f -
kubectl label --overwrite namespace kube-flannel pod-security.kubernetes.io/enforce=privileged
helm repo add flannel https://flannel-io.github.io/flannel/ --force-update
helm repo update
helm upgrade --install flannel flannel/flannel \
  --namespace kube-flannel \
  --set podCidr="${POD_CIDR}" \
  --wait --timeout 5m

kubectl wait --for=condition=Ready "node/${NODE_NAME}" --timeout=5m
log "Control plane + Flannel installation complete."
kubectl get nodes -o wide
kubectl get pods -n kube-flannel -o wide

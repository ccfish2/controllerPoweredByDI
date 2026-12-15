#!/usr/bin/env bash
# Join the Ubuntu ARM64 Vagrant data-plane VM to the existing Kubernetes 1.35.2
# control plane and wait for its kubelet to register. Flannel is deployed by the
# control plane and will automatically configure this node after it joins.
set -Eeuo pipefail
export DEBIAN_FRONTEND=noninteractive

K8S_VERSION="1.35.2"
K8S_REPO_MINOR="v1.35"
NODE_NAME="dp"
NODE_IP="192.168.56.111"
PRIVATE_IFACE="eth1"
NAT_IFACE="eth0"
CONTROL_PLANE_IP="192.168.56.101"
CRI_SOCKET="unix:///run/containerd/containerd.sock"
CGROUP_REBOOT_MARKER="/var/lib/k8s-lab/cgroup-v2-reboot-requested"

log() { echo "[$(date '+%F %T')] $*"; }
fail() { echo "ERROR: $*" >&2; exit 1; }

[[ "$(id -u)" -eq 0 ]] || fail "Run as root."
[[ "$(dpkg --print-architecture)" == "arm64" ]] || fail "Expected arm64 guest."

# A previously joined node can be safely reprovisioned. A partially configured
# node without kubelet.conf is not safe to overwrite.
if [[ ! -s /etc/kubernetes/kubelet.conf ]]; then
  residue=()
  for path in /etc/kubernetes /var/lib/kubelet /etc/cni/net.d \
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
    fail "Refusing to join over existing Kubernetes state. Recreate the dp VM or inspect and clean it manually."
  fi
fi

# Kubernetes 1.35 requires cgroup v2. Match the control-plane boot configuration.
cgroup_fs="$(stat -fc %T /sys/fs/cgroup 2>/dev/null || true)"
if [[ "${cgroup_fs}" != "cgroup2fs" ]]; then
  log "cgroup v2 is not active (detected: ${cgroup_fs:-unknown}); configuring GRUB."
  [[ -f /etc/default/grub ]] || fail "/etc/default/grub is missing."
  command -v update-grub >/dev/null 2>&1 || fail "update-grub is unavailable."
  if [[ -e "${CGROUP_REBOOT_MARKER}" ]]; then
    log "A cgroup-v2 reboot was already requested, but cgroup v2 is still inactive."
    log "Boot command line: $(cat /proc/cmdline)"
    fail "cgroup v2 did not activate after reboot."
  fi
  if ! grep -Eq '^GRUB_CMDLINE_LINUX_DEFAULT=.*systemd\.unified_cgroup_hierarchy=1([[:space:]\"]|$)' /etc/default/grub; then
    sed -i -E 's/^(GRUB_CMDLINE_LINUX_DEFAULT="[^"]*)"$/\1 systemd.unified_cgroup_hierarchy=1"/' /etc/default/grub
  fi
  if ! grep -Eq '^GRUB_CMDLINE_LINUX_DEFAULT=.*cgroup_no_v1=all' /etc/default/grub; then
    sed -i -E 's/^(GRUB_CMDLINE_LINUX_DEFAULT="[^"]*)"$/\1 cgroup_no_v1=all"/' /etc/default/grub
  fi
  update-grub
  install -d -m 0755 "$(dirname "${CGROUP_REBOOT_MARKER}")"
  date -Is >"${CGROUP_REBOOT_MARKER}"
  log "Scheduling reboot in 15 seconds. After dp returns, run: vagrant provision dp"
  systemd-run --unit=k8s-cgroup-v2-reboot --on-active=15s /bin/systemctl reboot
  exit 0
fi
log "cgroup v2 verified: ${cgroup_fs}"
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
sed -i 's/SystemdCgroup = false/SystemdCgroup = true/g' /etc/containerd/config.toml
if grep -Eq '^disabled_plugins[[:space:]]*=.*"cri"' /etc/containerd/config.toml; then
  fail "containerd CRI plugin is disabled."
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
install -d -m 0755 /etc/apt/keyrings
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

cat >/etc/crictl.yaml <<CRI
runtime-endpoint: ${CRI_SOCKET}
image-endpoint: ${CRI_SOCKET}
timeout: 10
debug: false
CRI
log "Checking containerd CRI with the packaged crictl..."
/usr/bin/crictl --version
/usr/bin/crictl info >/dev/null || {
  systemctl --no-pager --full status containerd >&2 || true
  ctr plugins ls >&2 || true
  fail "crictl cannot communicate with containerd."
}

# Pin kubelet to the host-only address so the node registers on the cluster
# network rather than advertising its NAT address.
cat >/etc/default/kubelet <<KUBELET
KUBELET_EXTRA_ARGS=--node-ip=${NODE_IP}
KUBELET

if [[ ! -s /etc/kubernetes/kubelet.conf ]]; then
  [[ -n "${KUBEADM_JOIN_COMMAND:-}" ]] || fail "KUBEADM_JOIN_COMMAND was not supplied by the Vagrantfile."
  [[ "${KUBEADM_JOIN_COMMAND}" == kubeadm\ join\ "${CONTROL_PLANE_IP}":6443\ * ]] \
    || fail "KUBEADM_JOIN_COMMAND must join ${CONTROL_PLANE_IP}:6443."
  log "Waiting for control-plane API at ${CONTROL_PLANE_IP}:6443..."
  api_ok=0
  for attempt in $(seq 1 60); do
    if timeout 3 bash -c "</dev/tcp/${CONTROL_PLANE_IP}/6443" 2>/dev/null; then
      api_ok=1
      break
    fi
    sleep 2
  done
  [[ "${api_ok}" -eq 1 ]] || fail "Cannot reach ${CONTROL_PLANE_IP}:6443 from dp."
  log "Joining ${NODE_NAME} (${NODE_IP}) to the Kubernetes cluster..."
  # The join command is provided as one environment variable by Vagrant.
  bash -c "${KUBEADM_JOIN_COMMAND} --cri-socket=${CRI_SOCKET} --node-name=${NODE_NAME}"
else
  log "This node already has /etc/kubernetes/kubelet.conf; skipping kubeadm join."
fi

log "Waiting for kubelet to become active..."
systemctl enable --now kubelet
for attempt in $(seq 1 60); do
  if systemctl is-active --quiet kubelet; then
    break
  fi
  sleep 2
done
systemctl is-active --quiet kubelet || fail "kubelet did not become active."
log "Data-plane provisioning complete. The control plane will apply Flannel via its DaemonSet."

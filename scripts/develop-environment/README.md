# Clean Kubernetes CP + Flannel lab (Vagrant / VMware Fusion / ARM64)

## Included
- `Vagrantfile`: CP and DP definitions, fixed private IPs.
- `audit-residue.sh`: read-only inspection for previous Kubernetes/CNI artifacts.
- `clean-lab.sh`: explicit, confirmation-gated destruction of CP and DP VMs.
- `install-cp-flannel.sh`: refuses to install if it detects Kubernetes/CNI leftovers.
- `verify.sh`: verifies guest IPs, routes, MACs, Kubernetes and Flannel.

## 1. Audit existing VMs before deleting anything
From this directory on the Mac:
```bash
chmod +x *.sh
vagrant up cp --provider=vmware_desktop
vagrant up dp --provider=vmware_desktop
./audit-residue.sh
```
The audit is read-only. It checks packages, Kubernetes/CNI directories, services,
interfaces, routes, processes and mounts. An empty `ip addr` output alone does not
prove that Kubernetes/CNI files or packages are absent.

## 2. Create a genuinely clean lab
If you do not need data from the existing VMs, run:
```bash
./clean-lab.sh --destroy
```
You must type `DESTROY-CP-DP`. This destroys the CP and DP Vagrant VMs and their
virtual disks. It does not remove the downloaded Vagrant box or this project.
This is the cleanest way to remove previous Cilium/Kubernetes state without
trying to guess every file that a previous installation may have left behind.

## 3. Recreate and provision
```bash
vagrant up cp --provider=vmware_desktop
vagrant up dp --provider=vmware_desktop
./verify.sh
```
CP provisioning installs Kubernetes 1.35.2 and Flannel using Pod CIDR
`10.244.0.0/16`. DP is created but is not joined to the cluster in this phase.

## 4. Reboot persistence test
```bash
vagrant halt
vagrant up cp --provider=vmware_desktop
vagrant up dp --provider=vmware_desktop
./verify.sh
```
Expected:
- CP eth1 = `192.168.56.101/24`
- DP eth1 = `192.168.56.111/24`
- Default route on both guests uses NAT interface eth0.
- CP Kubernetes node is Ready and Flannel pod is Running.

## Important
- The installer does not modify Netplan, assign guest IPs, or reboot the VM.
- It aborts if CP's eth1 does not own the expected private IP.
- It refuses to run if it detects prior Kubernetes/CNI state.
- `clean-lab.sh --destroy` is destructive. Review the audit and preserve anything
  important before confirming destruction.
- The CP install script is for a new VM and invokes `kubeadm init`; it is not an
  in-place Cilium-to-Flannel migration procedure.

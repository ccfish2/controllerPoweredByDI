#!/usr/bin/env bash
# Destructive host-side reset: destroys ONLY the Vagrant VMs named cp and dp.
# It does not delete the downloaded Vagrant box or this project directory.
set -Eeuo pipefail
cd "$(dirname "$0")"

if [[ "${1:-}" != "--destroy" ]]; then
  cat <<'USAGE'
This command destroys the Vagrant VMs cp and dp, including their virtual disks.
The Vagrant box cache and project files are retained.

First run the read-only audit:
  ./audit-residue.sh

Then, only if you intend to discard the current VM state:
  ./clean-lab.sh --destroy
USAGE
  exit 2
fi

echo "WARNING: This permanently deletes the virtual disks/state for VMs cp and dp."
read -r -p 'Type DESTROY-CP-DP to continue: ' answer
[[ "$answer" == "DESTROY-CP-DP" ]] || { echo "Cancelled."; exit 1; }

vagrant destroy -f cp dp
echo
echo "VMs destroyed. Recreate the clean lab with:"
echo "  vagrant up cp --provider=vmware_desktop"
echo "  vagrant up dp --provider=vmware_desktop"

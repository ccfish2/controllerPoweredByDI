#!/usr/bin/env bash
set -euo pipefail

# Build the little-endian eBPF object consumed by agent/ebpf.Manager.
# Usage: build.sh [output-directory]
OUT_DIR="${1:-build/ebpf}"
BPF_ARCH="${BPF_ARCH:-$(uname -m)}"
CLANG="${CLANG:-clang}"

case "${BPF_ARCH}" in
  amd64|x86_64)
    TARGET_ARCH="x86"
    ;;
  arm64|aarch64)
    TARGET_ARCH="arm64"
    ;;
  *)
    echo "unsupported BPF_ARCH=${BPF_ARCH} (expected amd64 or arm64)" >&2
    exit 2
    ;;
esac

if ! command -v "${CLANG}" >/dev/null 2>&1; then
  echo "clang compiler not found: ${CLANG}" >&2
  exit 2
fi

SRC_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRC="${SRC_DIR}/bpf/dolphin_tc.c"
if [[ ! -f "${SRC}" ]]; then
  echo "eBPF C source not found: ${SRC}" >&2
  exit 2
fi

# BPF compilation still consumes the build host's Linux UAPI headers. The
# TARGET_ARCH define describes the kernel architecture for BPF helper macros.
HOST_MULTIARCH="$(uname -m)-linux-gnu"
if [[ "$(uname -m)" == "aarch64" ]]; then
  HOST_MULTIARCH="aarch64-linux-gnu"
elif [[ "$(uname -m)" == "x86_64" ]]; then
  HOST_MULTIARCH="x86_64-linux-gnu"
fi

mkdir -p "${OUT_DIR}"
OUT="${OUT_DIR%/}/dolphin_bpfel.o"

echo "Building ${SRC}"
echo "  BPF target: bpfel"
echo "  kernel architecture: ${TARGET_ARCH}"
echo "  output: ${OUT}"

"${CLANG}" \
  -target bpfel \
  -D__TARGET_ARCH_${TARGET_ARCH} \
  -O2 -g \
  -Wall -Werror \
  -I"/usr/include/${HOST_MULTIARCH}" \
  -c "${SRC}" \
  -o "${OUT}"

if [[ ! -s "${OUT}" ]]; then
  echo "eBPF compiler did not produce a non-empty object: ${OUT}" >&2
  exit 1
fi

if command -v file >/dev/null 2>&1; then
  file "${OUT}"
fi
echo "eBPF object ready: ${OUT} ($(wc -c < "${OUT}") bytes)"

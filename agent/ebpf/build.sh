#!/usr/bin/env bash
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
OUT=${1:-"$ROOT/build/ebpf"}
CLANG=${CLANG:-clang}
BPF_ARCH=${BPF_ARCH:-arm64}
case "$BPF_ARCH" in amd64) TARGET_ARCH=x86 ;; arm64) TARGET_ARCH=arm64 ;; *) echo "unsupported BPF_ARCH: $BPF_ARCH" >&2; exit 2 ;; esac
mkdir -p "$OUT"
"$CLANG" -target bpf -D__TARGET_ARCH_${TARGET_ARCH} -O2 -g \
  -I/usr/include -I/usr/include/$(uname -m)-linux-gnu \
  -c "$ROOT/agent/ebpf/bpf/dolphin_tc.c" \
  -o "$OUT/dolphin_bpfel.o"
file "$OUT/dolphin_bpfel.o"

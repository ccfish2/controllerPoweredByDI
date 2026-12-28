# eBPF build and load diagnostics

This directory builds and loads the node-agent TC eBPF object.

## Build the object

From the repository root:

```bash
BPF_ARCH=arm64 CLANG=clang ./agent/ebpf/build.sh build/ebpf
file build/ebpf/dolphin_bpfel.o
```

The script accepts an output directory as its first argument. The Dockerfile passes
`/out/ebpf`; the Makefile passes `build/ebpf`. It exits non-zero if the compiler
fails or the object is absent/empty.

## Load diagnostics

The manager logs the object path, size, SHA-256, process architecture, program
instruction counts, map layouts, pinned-map reuse, verifier logging mode, and
the snapshot/link reconciliation stages.

By default, verifier instruction logging is enabled with a 16 MiB initial buffer.
To run the isolated verifier-log diagnostic (bypass the verifier log buffer while
keeping the same object, maps, and programs), set this environment variable on
the node-agent container:

```yaml
- name: EBPF_DISABLE_VERIFIER_LOG
  value: "1"
```

Then restart the node-agent Pod and inspect its logs. This is a diagnostic switch,
not a recommended permanent setting. If the program loads with logging disabled
but fails with logging enabled, investigate the kernel/libbpf verifier-log
interface. If it still fails, the failure is independent of the verifier log
buffer and the full `BPF_PROG_LOAD` arguments/kernel compatibility need further
inspection.

Do not compare the resulting test with a different object build: use the logged
SHA-256 to confirm the object is identical between runs.

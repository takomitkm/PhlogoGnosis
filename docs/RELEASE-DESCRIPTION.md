## PhlogoGnosis release assets

This release contains raw downloadable assets only. There are no archive bundles, `.sha256` files,
`.txt` files, or build-info text files in the release asset list. GitHub displays a digest for each
asset; use that digest if local verification is needed.

### What the CLI assets are

- `phlogognosis-agent` is the integration/production CLI. It is used with Mihomo/Xray-style hosts
  to measure a dedicated group, compute a recommendation, and apply it to a live selection group.
- `phlogognosis-demo` is the demo/self-test CLI. It runs the embedded loopback direct-path scenario
  and demonstrates measurement, decision, failover, and recovery behavior.
- `phlogo-e2e` is not published as a release asset because it is a developer validation harness that
  requires external proxy binaries and host-specific configuration.

### C ABI assets

The `libphlogognosis.so`, `libphlogognosis.h`, and `example.c` assets are the Linux/amd64 v1
`package main` cgo bridge. It exposes small stateless helper functions and is not a measurement
daemon.

### Platform notes

- `v1` is the generic x86-64 baseline; `v2` and `v3` require newer x86-64 CPUs.
- Android arm64 binaries use Go's Android target and the Android dynamic linker. They are
  cross-compiled release binaries and have not been executed on-device in this workflow.
- Windows arm64 binaries are cross-compiled release binaries and have not been executed on a
  Windows ARM64 runner in this workflow.
- No legacy Go toolchain variants are published: `go.mod` requires Go 1.26.0 and Go binaries bundle
  their runtime.

### Validation

The workflow verifies that every published target compiles. For the tag build, artifacts are
uploaded to this release. Manual `workflow_dispatch` runs are dry-run builds and do not modify the
release.

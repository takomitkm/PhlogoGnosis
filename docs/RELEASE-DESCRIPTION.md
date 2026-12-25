## PhlogoGnosis release assets

This release contains raw downloadable assets only. There are no archive bundles, `.sha256` files,
`.txt` files, or build-info text files in the release asset list. GitHub displays a digest for each
asset; use that digest if local verification is needed.

### Release notes

- This release upgrades the required Go toolchain from Go 1.26.12 to Go 1.27.5 (`go.mod`).
  Third-party dependencies and GitHub Actions versions are unchanged.
- Native Linux/amd64 was built and verified with Go 1.27.5: `gofmt`, `go vet`, `go build`,
  `go test`, `-race` tests, adapter integration, scoring, tagged tests, benchmarks, fuzz smoke, and
  the C shared library build/example were checked.
- Linux/arm64 was cross-compiled with Go 1.27.5 and was not run on an arm64 host.
- **Not verified on real runtimes for this release:** Windows amd64/arm64, macOS amd64/arm64, and
  Android arm64 assets are cross-compiled. CI provides compile-only checks (Windows/macOS) and a
  Windows unit subset, but these platforms were not executed end-to-end.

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
- Windows (amd64 and arm64) and macOS (amd64 and arm64) binaries are cross-compiled release
  binaries; they are not executed end-to-end in this workflow. CI runs a Windows unit subset and
  compile-only checks.
- No legacy Go toolchain variants are published: `go.mod` requires Go 1.27.5 and Go binaries bundle
  their runtime.

### Validation

The workflow verifies that every published target compiles. Linux targets were additionally
verified with Go 1.27.5 before release. For the tag build, artifacts are uploaded to this release.
Manual `workflow_dispatch` runs are dry-run builds and do not modify the release.

# Building

Requirements:

- Go 1.26.0 or newer (verified with Go 1.26.8 on linux/amd64 and by GitHub Actions on Ubuntu, Windows, and macOS).
- The only external Go module is `github.com/google/uuid`, declared in `go.mod` and pinned in `go.sum`.

## Local checks

```bash
gofmt -l .
go vet ./...
go test ./...
go list ./...
```

The GitHub Actions workflow `.github/workflows/go-verify.yml` performs formatting checks, vet,
build, tests, race tests, tagged tests, and a native `c-shared` build check.

## Command entry points

- `cmd/phlogognosis-agent` — selection agent helper
- `cmd/phlogognosis-demo` — embedded direct-path demo
- `cmd/phlogo-e2e` — developer/host validation harness; not published as a user-facing release asset
- `cbindings/` — C ABI bridge built as a shared library

## C shared library

`cbindings/` is a `package main` cgo wrapper. Build it with a C toolchain available:

```bash
CGO_ENABLED=1 go build -buildmode=c-shared -o libphlogognosis.so ./cbindings
```

The generated header is `libphlogognosis.h`. Exported functions return NUL-terminated JSON strings;
call `phlogo_free_string` on each returned pointer. See `cbindings/README.md` and
`cbindings/example.c.tmpl`.

Because `-buildmode=c-shared` requires cgo and a target C toolchain, release automation currently
builds the shared library only for linux/amd64 with `GOAMD64=v1`. Other architectures are not
published as `.so` assets in this release flow.

## Release assets

Tag pushes matching `v*` run `.github/workflows/release.yml`. `workflow_dispatch` is supported for
dry-run build verification and does not create or overwrite a Release.

Published CLI targets:

| OS/arch | CPU variants | Asset form |
|---|---|---|
| Linux amd64 | v1, v2, v3 | `.tar.gz` + `.sha256` |
| Linux arm64 | base | `.tar.gz` + `.sha256` |
| Windows amd64 | v1, v2, v3 | `.zip` + `.sha256` |
| macOS amd64 | v1, v2, v3 | `.tar.gz` + `.sha256` |
| macOS arm64 | base | `.tar.gz` + `.sha256` |

Each CLI archive contains `phlogognosis-agent` and `phlogognosis-demo` plus a build-info text file.
`v1` is the generic amd64 baseline; `v2`/`v3` are explicitly labelled and require newer x86-64 CPUs.

Additional asset:

- `phlogognosis-<version>-c-shared-linux-amd64-v1/` files:
  `libphlogognosis.so`, `libphlogognosis.h`, `example.c`, build info, and `SHA256SUMS`.

Naming pattern:

```text
phlogognosis-<version>-<os>-<arch>[-<cpu>].tar.gz
phlogognosis-<version>-<os>-<arch>[-<cpu>].zip
```

## Go version boundary

`go.mod` declares `go 1.26.0` and is not lowered for asset-matrix convenience. Go binaries bundle
their runtime, so this release flow does not publish duplicate “legacy Go” variants. Older
toolchains are explicitly excluded unless a separate compatibility branch with tests exists.

## Verifying downloads

For an archive and its `.sha256` file:

```bash
sha256sum -c phlogognosis-v0.1.0-reconstructed-linux-amd64-v1.tar.gz.sha256
```

For CLI binaries inside the archive:

```bash
tar -xzf phlogognosis-v0.1.0-reconstructed-linux-amd64-v1.tar.gz
./phlogognosis-agent -h
./phlogognosis-demo -h
```

For the C shared library, compile the included example:

```bash
cc example.c -L. -lphlogognosis -Wl,-rpath,. -o example
./example
```

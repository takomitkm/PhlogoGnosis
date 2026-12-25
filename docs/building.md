# Building

Requirements:

- Go 1.27.5 or newer (verified with Go 1.27.5 on linux/amd64). GitHub Actions runs the full test suite on Ubuntu, a unit subset on Windows, and compile-only checks for Windows and macOS; Windows and macOS runtimes are not executed end-to-end.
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

Release assets are **raw downloadable files**, not archives. GitHub Release shows asset digest
information; this workflow does not publish separate `.sha256` files.

Published CLI targets:

| OS/arch | CPU variants | Asset form |
|---|---|---|
| Linux amd64 | v1, v2, v3 | raw executables |
| Linux arm64 | base | raw executables |
| Windows amd64 | v1, v2, v3 | raw `.exe` executables |
| macOS amd64 | v1, v2, v3 | raw executables |
| macOS arm64 | base | raw executables |
| Windows arm64 | base | raw `.exe` executables |
| Android arm64 | base | raw executables |

Each CLI target publishes two files:

```text
phlogognosis-agent-<os>-<arch>[-<cpu>][.exe]
phlogognosis-demo-<os>-<arch>[-<cpu>][.exe]
```

`v1` is the generic amd64 baseline; `v2`/`v3` are explicitly labelled and require newer x86-64 CPUs.

Additional raw C ABI assets:

```text
libphlogognosis.so
libphlogognosis.h
example.c
```

They are built for linux/amd64 with `GOAMD64=v1`.

## Go version boundary

`go.mod` requires `go 1.27.5` and is not lowered for asset-matrix convenience. Go binaries bundle
their runtime, so this release flow does not publish duplicate “legacy Go” variants. Older
toolchains are explicitly excluded unless a separate compatibility branch with tests exists.

## Verifying and running downloads

GitHub Release displays a digest for each asset. After downloading, inspect it locally with:

```bash
sha256sum phlogognosis-agent-linux-amd64-v1
```

Make a CLI executable and check its help:

```bash
chmod +x phlogognosis-agent-linux-amd64-v1 phlogognosis-demo-linux-amd64-v1
./phlogognosis-agent-linux-amd64-v1 -h
./phlogognosis-demo-linux-amd64-v1 -h
```

For the C shared library:

```bash
cc example.c -L. -lphlogognosis -Wl,-rpath,. -o example
./example
```

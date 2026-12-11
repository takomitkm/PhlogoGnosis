# Testing

## Standard test suite

```bash
go test ./...
go vet ./...
gofmt -l .
```

All standard tests passed in the reconstruction workspace with Go 1.26.8 on linux/amd64.

## Host-capability tests

Packages under `testing/` are environment-dependent:

- `testing/netem` — requires Linux `tc` with netem support
- `testing/mptcp` — requires MPTCP-capable kernel/userland
- `testing/pmtu` — path-MTU behavior checks
- `testing/stun` — IPv6/STUN scenarios
- `testing/multihop` — multi-hop chain tests

They are intentionally separated so the core test suite remains reproducible in ordinary CI.

## E2E commands

`cmd/phlogo-e2e` and the Mihomo/Xray adapter tests are helpers for real-proxy validation. External
proxy binaries are not vendored in this repository. Running those checks requires a controlled
environment and is outside the default `go test ./...` suite.

## Red-green discipline

When changing decision/scoring behavior, add a deterministic test that fails on the old behavior
and passes on the new one. Do not weaken assertions merely to make tests pass.

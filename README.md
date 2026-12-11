# PhlogoGnosis

PhlogoGnosis is an embedded Go library for measuring candidate network paths, recording
observations with explicit state/provenance, and producing explainable path recommendations for a
host application. It does not carry user traffic by itself: a host supplies candidate paths and
dialers through the engine contract, and PhlogoGnosis measures, ranks, and returns decisions.

This repository is a reconstructed snapshot. It intentionally contains a small, auditable subset
of the earlier implementation, with inherited or rights-uncertain material removed.

## Scope

Current capabilities in this snapshot:

- **Domain model** — node and path identity, path templates/instances, hops, endpoint and target
  scopes, revisions, generations, and observations with `measured`, `zero`, `unknown`, `failed`,
  and `unsupported` states (`domain/`).
- **Engine contract** — optional interfaces for catalogs, stream/packet dialers, probes, telemetry,
  and selection sinks (`engine/`). Unsupported capabilities return
  `engine.ErrCapabilityUnsupported`.
- **Measurement** — registry of matrices/macros, bounded execution, HTTP and throughput probes,
  UDP/STUN/NAT classification, QUIC probing, path-MTU discovery, GeoIP/IP-stack macros, and a
  restricted script macro runner (`measurement/`).
- **Scheduler** — bounded global/per-path work, retries, cancellation, periodic and adaptive
  probing (`scheduler/`).
- **Selection** — hard filtering, confidence/exploration handling, workload ranking, hysteresis,
  confirmations, cooldown, and decision validation (`selection/`).
- **Scoring support** — multi-metric scoring and summary helpers (`scoring/multi.go`,
  `scoring/summary.go`). The earlier EWMA implementation was excluded and is not rebuilt here.
- **Storage** — local JSON-backed run records, path metadata, recommendations, and feedback
  (`storage/`).
- **Security** — target validation for measurement probes, including host/CIDR policy and
  DNS-rebinding-sensitive resolution (`security/`).
- **Adapters** — generic host integration plus standalone/Mihomo/Xray helper adapters
  (`adapters/`, `cmd/phlogognosis-agent`).

## Architecture overview

```text
host application / adapter
        |
        | supplies catalog + dialers/probes
        v
engine contract  -> domain model -> measurement registry/executor
        |                              |
        |                              v
        |                        observation series
        v
selection decision engine <- scoring summaries/multi-metric helpers
        |
        v
validated SelectionDecision -> host optimization sink
```

Core packages should not import adapter packages. `adapters/` and `cmd/` are integration surfaces;
the reusable library is `domain`, `engine`, `measurement`, `scheduler`, `scoring`, `security`,
`selection`, `storage`, `config`, and `observability`.

## Build and test

Verified with Go 1.26.8 on linux/amd64:

```bash
gofmt -l .
go vet ./...
go test ./...
go list ./...
```

The repository also contains a `go-verify` GitHub Actions workflow that runs formatting checks,
vet, build, and tests.

To run the embedded direct-path demo:

```bash
go run ./cmd/phlogognosis-demo -local
```

## Development status

- The extracted implementation builds and its Go test suite passes.
- Long-term EWMA scoring, redaction helpers, legacy documentation, legacy OpenAPI artifacts, and
  binary brand assets were intentionally not retained.
- Some earlier capabilities remain out of scope for this reconstructed snapshot; see
  `docs/compliance/provenance/EXTRACTION-REPORT.md` and `EXCLUDED-MATERIAL.md`.

## Licensing status

Licensing is **pending**. No general license to use, modify, or distribute this project has yet
been granted in this repository. No license file is included. The maintainers will handle
licensing separately.

This notice is neutral and does not claim that either maintainer has granted permissions that
have not been documented.
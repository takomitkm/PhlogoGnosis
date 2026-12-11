# Development

## Layout

- `domain/` — identity, catalogs, observations, paths, targets
- `engine/` — host contract interfaces
- `measurement/` — registry, executor, and macros
- `scheduler/` — budgets, retries, cancellation, periodic probing
- `selection/` — ranking and decision validation
- `scoring/` — multi-metric scoring and summaries only
- `security/` — probe target validation
- `storage/` — local JSON persistence
- `config/` — configuration types/defaults
- `observability/` — minimal slog initialization
- `adapters/` — host integration helpers
- `cmd/` — demo, E2E helper, and agent commands

## Testing conventions

- Tests are ordinary Go tests; run `go test ./...`.
- `testing/` contains host-capability checks (netem, MPTCP, STUN/IPv6, PMTU, multihop). Some are
  environment-gated and may report no test files in ordinary CI.
- Do not add fake measurements. Probes should either measure through the supplied path or report an
  explicit unavailable/unsupported state.

## Excluded areas

Do not reintroduce these without a fresh provenance review:

- the archived EWMA scoring implementation and its golden fixture;
- the earlier secret redaction implementation;
- archived legacy product documentation or OpenAPI specifications;
- brand image assets from the old repository;
- the original repository LICENSE.

See `docs/compliance/provenance/EXCLUDED-MATERIAL.md` for details.

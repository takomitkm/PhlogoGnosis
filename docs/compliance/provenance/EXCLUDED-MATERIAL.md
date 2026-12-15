# Excluded Material

The following categories were excluded from the reconstructed repository. The list is derived from
the audit ledger and provenance manifest, not from a short handwritten guess.

## Blocked upstream-derived implementation

- `scoring/engine.go` — audited class C; declared port of upstream `internal/scoring/scoring.go`.
- `scoring/engine_test.go` — ported test of the same component; also contains OPaimon-authored test
  additions.

Replacement: `scoring/result.go`, an independent minimal result/status/clamp type with no EWMA
formula, constants, or algorithm.

## Blocked rights-uncertain logging/redaction material

- `observability/redact/redact.go`
- `observability/redact/redact_test.go`
- `observability/observability.go`

Reason: OPaimon substantially rewrote the source implementation (`redact.rs`, 116 -> 422 lines) in
commit `43857cf`; permission to relicense/reuse is not documented. The `observability/redact`
namespace was excluded conservatively, including `target.go`, despite its independent class-D
audit status.

Replacement: `observability/observability.go`, an independent minimal slog JSON initializer with no
secret-field-detection design.

## Original license

- `LICENSE` — not copied. The task requires the new repository to remain without an explicit
  license until maintainers decide separately.

## Upstream-derived and OPaimon-affected documentation

All old `README.md` and `docs/**` content was excluded and replaced by newly drafted docs. After
PR #1, OPaimon approved the license proposal and explicitly authorized use of their documentation
identity; the rewritten docs are now attributed in the follow-up documentation commit. Specific
blocked categories from the old tree:

- `docs/archive/legacy-product/*.md` — adapted upstream documentation.
- `docs/archive/legacy-product/openapi/spec.yaml` — near-verbatim upstream OpenAPI copy.
- `docs/archive/rebuild-legacy/**` — historical records containing OPaimon-authored content.
- `assets/phlogognosis.png` — logo created by OPaimon.

## Out-of-scope workflow

- `.github/workflows/e2e-build.yml` — downloads external proxy binaries and builds E2E artifacts.
  Excluded from this initial audited snapshot.
- `.github/workflows/netem.yml` — host-capability CI; excluded from this initial snapshot.

## Notes

The complete machine-readable list is in `FILE-MANIFEST.csv`; each row records the decision and
evidence reference. The private internal manifest preserves author emails for maintainer use and is
not part of the public report set.

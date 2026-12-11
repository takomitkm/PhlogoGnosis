# Validation Report

Environment: Go 1.26.8 linux/amd64 (WSL Ubuntu). Reconstruction workspace:
`S:pps\llmgentwork\.tmp\phlogognosis-rebuild-20261211	arget`.

## Commands and results

| Command | Exit code | Output |
|---|---:|---|
| `gofmt -l .` | 0 | empty (after formatting the two independent replacements and patching one test name/comment) |
| `go vet ./...` | 0 | empty |
| `go test ./...` | 0 | all listed packages OK or no test files |
| `go list ./...` | 0 | 30 packages |

Raw outputs are retained outside the target repository in the reconstruction workspace `raw/`
(`gofmt-list-final2.txt`, `go-vet-final2.txt`, `go-test-final2.txt`, `go-list-final.txt`).

## Test summary

`go test ./...` succeeded for:

adapters/generic, adapters/mihomo, adapters/standalone, adapters/xray, cmd/phlogo-e2e,
cmd/phlogognosis-agent, config, domain, engine, internal/agentapi, internal/socks, measurement,
measurement/netmacro, measurement/pmtu, measurement/quicprobe, measurement/scriptmacro,
observability, scheduler, scoring, security, selection, storage.

Packages with no test files: cmd/phlogognosis-demo, examples/integrations, measurement/defaults,
testing/mptcp, testing/multihop, testing/netem, testing/pmtu, testing/stun.

## Structural checks

- No `LICENSE` file in the target.
Manifest hash check: 102 exact-retained files matched byte-for-byte; three files are recorded as
`retain_with_integrity_patch` because small integration-only edits were made
(`.github/workflows/go-verify.yml`, `selection/decision.go`, `selection/decision_test.go`).
- No `docs/archive/**` or `docs/refactor/**` from the old tree.
- No `observability/redact/**` directory.
- No `scoring/engine.go` or `scoring/engine_test.go`.
- No old logo asset.
- No E2E/netem workflows.
- Git history contains only newly created reconstruction commits, no archived refs.
- No push performed.

## Known failures

None in the final validation run. Early validation found two new replacement files not gofmt-clean;
they were formatted and revalidated. One stale CI test-name reference (`TestEWMABaselineFixture`)
was changed to `go test ./scoring -v`, and a test/comment name was changed from EWMA-specific to
long-term-profile wording.

## Deviations from original baseline

- Long-term EWMA scoring is absent.
- Secret redaction helpers are absent.
- Legacy/compat docs and archived OpenAPI files are absent.
- E2E and netem workflows are absent.
- The original LICENSE is absent; licensing is pending.

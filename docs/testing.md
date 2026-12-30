# Testing

## Standard test suite

```bash
go test ./...
go vet ./...
gofmt -l .
```

All standard tests pass with Go 1.27.5 on linux/amd64.

## Pareto pre-filter tests

`selection/pareto_test.go` and `selection/pareto_integration_test.go` cover the
optional Pareto layer with an independent O(n^2*m) reference oracle:
missing/duplicate/non-finite (NaN, +/-Inf) metrics, all direction mixes, config
validation and snapshot isolation, Pareto-only metric aggregation without
confidence leakage, sort-order compatibility, constructor compatibility
(`NewDecisionEngine` vs `NewDecisionEngineChecked`, including `initErr` behavior
on invalid config), and hysteresis/failover integration.
`selection/pareto_candidates_test.go` holds the candidate-algorithm differential
suite (1338 cases) and the AoS-vs-SoA prototype benchmark.
`selection/pareto_bench_test.go` is the deterministic benchmark harness: the
Original and Optimized benchmarks share the same spec matrix (`fairParetoSpecs`,
`decideFairSpecs`, `aggregateFairSpecs`) so every speedup compares identical
inputs, and the full `DecisionEngine.Decide` baseline runs the same pipeline
(`decideWithPareto`) with only the pairwise Pareto algorithm swapped in.
Run fuzzing with:

```bash
go test ./selection -run '^$' -fuzz=FuzzParetoFilter -fuzztime=10s
```

`selection/numeric_safety_test.go` covers the finite-value boundary of the
whole decision pipeline: strict weak ordering of `compareRank`, finite-only
aggregation/`AggLatest`, confidence, hard-constraint fail-closed behavior,
relative-gain/hysteresis, weights, runtime health, an end-to-end `Decide`
regression, a randomized property test and `FuzzDecideNonFinite`.
`domain/observation_evidence_test.go` and `selection/confidence_evidence_test.go`
cover the observation evidence contract: `Observation.Validate()` rejects
non-finite values and non-finite/out-of-[0,1] confidence (zero confidence for
non-value states stays valid), `PassiveSample.Validate()` rejects non-finite
fields, and selection excludes illegal-confidence samples from aggregation,
confidence, constraints, health outcomes and end-to-end decisions.
Threshold-validation entry points added in review rounds 4–7 are covered by
direct-construction tests at each public boundary (never only through a
downstream constructor): `TestDecisionConfigValidate` +
`TestNewDecisionEngineCheckedRejectsNonFiniteThresholds` +
`TestNaNMinConfidenceCannotBypassGate` /
`TestNaNMarginCannotBypassSwitchGate` (selection),
`TestLegacySelectionThresholdsRejectNonFinite` and the `decision.*` NaN cases
(config/config_test.go), and `TestSwitchMarginValidateDirect` in
`adapters/mihomo/config_test.go` / `adapters/xray/config_test.go`. The legacy
node-era selector gate is covered by `selection/selector_numeric_test.go`
(`Policy.Validate` absolute score-difference semantics — finite only, no
[0,1] bound — plus checked/legacy constructors, `initErr` with no state
mutation, and a NaN-margin bypass control). Every guard has a red-green record
(always-false predicate substitution that keeps compilation, asserting
"NaN accepted" failures).

`selection/numeric_bench_test.go` contains the numeric-safety benchmarks
(`BenchmarkAggregateMetric`, `BenchmarkCompareRank`, `BenchmarkSortEvaluated`,
`BenchmarkAssignWeights`, `BenchmarkRelativeGainLexicographic`,
`BenchmarkDecisionEngineNonFinite`) over finite/1%/10%/50%/all-invalid
distributions.

Run the fair benchmarks with:

```bash
go test ./selection -run '^$' -bench 'Pareto' -benchmem -count=5
go test ./selection -run '^$' -bench 'AggregateMetric|CompareRank|SortEvaluated|AssignWeights|RelativeGain|DecisionEngineNonFinite' -benchmem -count=5
```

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

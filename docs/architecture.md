# Architecture

This document describes only the code retained in the reconstructed repository.

## Package boundaries

| Package | Responsibility |
|---|---|
| `domain` | Node/path identity, catalog snapshots, targets, observations, revisions and generations |
| `engine` | Optional host interfaces for catalogs, dialers, probes, telemetry, and selection application |
| `measurement` | Matrix/macro registry and bounded execution engine |
| `measurement/netmacro`, `pmtu`, `quicprobe`, `scriptmacro` | Concrete measurement macros |
| `scheduler` | Work budgets, retries, cancellation, periodic/adaptive probing |
| `scoring` | Multi-metric scoring and summary helpers; no long-term EWMA implementation |
| `selection` | Hard filters, workload ranking, hysteresis, confirmations, cooldown, decision validation; optional Pareto pre-filter (disabled by default) |
| `security` | Probe-target validation and policy checks |
| `storage` | Local JSON persistence for run records, paths, recommendations, feedback |
| `config` | Configuration types and defaults |
| `observability` | Minimal JSON `slog` initialization |
| `adapters/generic` | Host-neutral session wiring |
| `adapters/standalone`, `adapters/mihomo`, `adapters/xray` | Integration helpers and selection agents |
| `cmd/` | Demo, E2E helper, and agent commands |

Core packages do not import adapter packages. Adapters translate host-specific objects into
`domain` types and call the generic session.

## Data flow

1. A host or adapter describes candidate paths and supplies the ability to dial/probe through them.
2. `domain` assigns stable identity/generation metadata and stores observation series.
3. `measurement` executes registered matrices/macros and emits observations. Each observation has
   a state (`measured`, `zero`, `unknown`, `failed`, `unsupported`) and provenance.
4. `selection` reads the latest valid observations, applies hard constraints and workload policies,
   and emits an explainable ranked recommendation with reasons and weights.
5. `storage` optionally persists runs, paths, recommendations, and feedback locally.
6. The host validates and applies the decision through `engine.OptimizationSink`.

## Pareto pre-filter boundary

`selection.DecisionConfig.Pareto` is optional and disabled by default. When
enabled, `paretoFilter` runs after hard constraints/confidence and before the
lexicographic sort of eligible candidates. It aggregates Pareto-only metrics
for dominance checks only (never confidence, constraints, ranking, or
`MissingMetrics`), keeps candidates with any missing or non-finite (NaN, ±Inf)
metric, and records one verified domination witness reason per excluded path
(`ExcludedPath.Reasons` is a list of reasons, not a contract guaranteeing all
dominators). `NewDecisionEngine` preserves the original signature and retains
an invalid configuration (`DecisionConfig` thresholds or the Pareto layer)
as an `initErr` reported by `Decide`; `NewDecisionEngineChecked` is the
recommended entry point for new code and returns the error immediately. Both
constructors share initialization logic and snapshot the configuration. The
legacy node-era `Selector` follows the same pattern with `Policy.Validate` /
`NewSelectorChecked` / `initErr`; its `MinScore` and `SwitchMargin` are
absolute score differences (required finite, deliberately not bounded to
[0,1] like the DecisionEngine relative-gain margin). See `docs/pareto-optimization-report.md`.

### Finite-value boundary

The selection pipeline consumes measurements through a single finite-value
rule (`isFiniteMetric`: not NaN, not ±Inf) and a legal-confidence rule
(`isLegalConfidence`: finite and within [0,1]). `aggregateMetric` only
aggregates fresh finite samples with legal confidence (including `AggLatest`,
which takes the newest fresh usable sample); a metric with no usable sample
stays `Present=false`. Hard constraints (`present`/`min`/`max`) fail closed on
missing, non-finite or illegally-confident values (`missing metric <name>` vs
`invalid non-finite metric: <name>` vs `invalid confidence for metric:
<name>`), `compareRank` treats non-finite values as unusable (sorted after
usable values, strict weak ordering), `metricConfidence` only counts finite
values with legal confidence, `relativeGainLexicographic` skips keys unless
both sides are usable, `assignWeights` ignores non-finite weights and emits
finite non-negative weights summing to 1, and `outcome` only counts fresh
finite values with legal confidence (or explicit `MetricFailed` states) as
runtime-health evidence. The domain boundary is fail-closed as well:
`Observation.Validate()` rejects non-finite values and any confidence that is
non-finite or outside [0,1], and `PassiveSample.Validate()` rejects non-finite
values; selection does not call `Validate()` per observation and applies the
same filter when consuming observations. Pareto filtering uses the same
predicate.

## Security boundary

`security.Policy` validates probe targets before dialing. Hosts should deny loopback/private/
link-local/metadata targets unless explicitly configured for a controlled test environment. DNS
resolution is handled before dialing so rebinding is detectable. The core does not store proxy
credentials.

## Scoring boundary

This snapshot contains only independent multi-metric and summary helpers. Long-term EWMA scoring
was excluded because its earlier implementation was audited as an AGPL-derived port. `selection`
carries an optional explanatory `scoring.ScoreResult`; it is not a real-time ranking key.

## Persistence

`storage.Store` writes local JSON state. Older schema concepts are not imported. The reconstructed
snapshot uses only the fields required by the retained implementation.

## Platform notes

Verified build/test environment: Go 1.27.5 on linux/amd64. Windows and macOS assets are
cross-compiled and checked by CI compile-only/unit gates, not executed end-to-end. Linux-only tests
under `testing/` depend on host capabilities (for example `tc`/netem or MPTCP) and report no test
files/skip as appropriate in ordinary environments. CI runs on Ubuntu.
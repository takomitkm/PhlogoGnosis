# API and CLI surfaces

This is an embedded Go library, not a network service. The public surface is the exported Go API
in `domain`, `engine`, `measurement`, `scheduler`, `selection`, `security`, and `storage`.

Key entry points:

| Area | Symbols |
|---|---|
| Domain identity | `domain.NewNode`, `domain.NewNodeID`, `domain.NewPathInstance`, `domain.ComputeIdentity` |
| Engine contract | `engine.CatalogSource`, `engine.StreamDialer`, `engine.PacketDialer`, `engine.PathProbe`, `engine.OptimizationSink` |
| Measurement | `measurement.NewRegistry`, `measurement.NewExecutor`, `measurement.Registry.RegisterMacro`, `measurement.Executor.Run` |
| Scheduler | `scheduler.NewScheduler` and budget/cancellation controls |
| Selection | `selection.NewSelector` (compatibility constructor), `selection.NewSelectorChecked` (returns error), `selection.NewDecisionEngine` (compatibility constructor), `selection.NewDecisionEngineChecked` (returns error), `selection.NewPolicyRegistry`, `selection.DecisionEngine.Decide` |
| Security | `security.NewGuard`, `security.Policy` |
| Storage | `storage.NewStore` |

Commands:

| Command | Purpose |
|---|---|
| `go run ./cmd/phlogognosis-demo -local` | Embedded local direct-path demo with real sockets |
| `go run ./cmd/phlogognosis-agent -config <file>` | Selection agent helper for external proxy engines |
| `go run ./cmd/phlogo-e2e` | E2E helper; see command flags in source |

## Measurement confidence

`measurement.Executor.Run` applies one criterion to confidence on both inputs:
finite and within `[0,1]`. The two inputs differ in what an explicit zero means:

- `Request.Confidence` is the request default: zero means "unspecified" and
  resolves to `1` for matrices without a per-key macro override. A value
  outside the criterion is rejected before any matrix resolves and before any
  macro starts, with
  `measurement: request confidence %v must be finite and within [0,1]`.
  Previously a NaN or negative value fell through the `req.Confidence > 0` test
  and silently became the default `1`, so a caller that passed an unusable
  value received full confidence.
- A `MacroOutput.Confidence` entry that satisfies the criterion is taken
  literally, including an explicit zero: it stays a zero-confidence sample (it
  is not rewritten to the request default or `1`), and the same macro's other
  keys keep their own confidence.
- A `MacroOutput.Confidence` entry that violates the criterion is malformed
  producer output, not a confidence signal. A value-carrying result cannot keep
  its value under a legalized confidence `0` (selection accepts `0` as legal
  evidence), so the matrix is discarded to `MetricUnknown` with `Value == nil`,
  confidence `0`, and reasons naming both the defect
  (`confidence for <key> is <value>: must be finite and within [0,1]`) and the
  discarded value (`value discarded: illegal macro confidence`) in
  `MatrixResult.Reasons`. It is never forwarded verbatim, never rewritten to
  `1`, and the discard does not turn it into `MetricFailed`, so it cannot
  fabricate a runtime-health failure. The discard is isolated to the defective
  key; the macro's other keys keep their values and confidence, and a real
  macro failure, explicit failed state, or error-keyed failure stays
  `MetricFailed`.

`MatrixResult.Confidence` therefore always satisfies the criterion
`domain.Observation.Validate` and `selection` apply, and a value-carrying
result is never emitted with a legalized confidence that would make malformed
producer output look like valid decision evidence.

## Numeric safety in selection

`DecisionConfig.Validate` rejects non-finite or out-of-range `MinConfidence`
and `SwitchMargin` (both must be finite and within [0,1]; zero is valid and
keeps its existing meaning: no confidence gate / any positive gain passes).
`NewDecisionEngineChecked` returns this error at construction; the legacy
`NewDecisionEngine` stores it as the engine initialization error and every
`Decide` call returns it before touching any runtime state, so a NaN
`MinConfidence` can never bypass the confidence gate (`confidence < NaN` is
always false) and a NaN `SwitchMargin` can never bypass the switch-margin gate
(`gain < NaN` is always false). The `config.Config.Validate()` file/config
layer rejects the same non-finite thresholds too (`math.IsNaN` guard added
alongside its `<0 || >1` range check, since ±Inf were already excluded there),
so both the config boundary and the selection engine boundary are fail-closed
for NaN/±Inf `MinConfidence`/`SwitchMargin`; an out-of-range or non-finite
value is rejected at whichever layer is reached first.

The legacy node-era `selection.Selector` follows the same pattern:
`selection.Policy.Validate` (exported) requires `MinScore` and `SwitchMargin`
to be finite — these are absolute score differences against `clamp01`-normalized
multi-metric scores, deliberately NOT bounded to [0,1] like the DecisionEngine
relative-gain margin. `selection.NewSelectorChecked(policy) (*Selector, error)`
is the checked constructor; the legacy `selection.NewSelector(policy) *Selector`
keeps its signature, stores the error as the selector initialization error and
returns it from `Decide` before any per-target state is created.


Selection treats NaN, ±Inf and illegal confidence (non-finite or outside [0,1])
as unusable measurement evidence. Only fresh finite observations with legal
confidence are aggregated; observations whose value is NaN/±Inf or whose
confidence is illegal never satisfy hard constraints, never order ahead of
usable values, never raise confidence or change weights, never enter
relative-gain/hysteresis comparisons, and never count as runtime-health success
or failure evidence (except that `MetricFailed` stays an explicit failure). A
matrix result discarded by the measurement layer for malformed macro confidence
arrives as `MetricUnknown` without a value (see "Measurement confidence"), so it
is not aggregated and contributes neither health success nor failure evidence.
Constraint failure reasons distinguish missing data
(`missing metric <name>`), non-finite values (`invalid non-finite metric:
<name>`) and illegal confidence (`invalid confidence for metric: <name>`).

The domain boundary is fail-closed too: `domain.Observation.Validate()` rejects
non-finite `Value` under value-carrying states and any `Confidence` that is
non-finite or outside [0,1] (zero confidence for non-value states such as
unknown/failed/unsupported remains valid), and `domain.PassiveSample.Validate()`
rejects non-finite values. Selection still does not call `Validate` per
observation; it applies the same finite-value and legal-confidence filter when
consuming observations. See `docs/pareto-optimization-report.md` §2.6.

## Selection engine constructor compatibility

`selection.NewDecisionEngine(policies, cfg)` keeps its original single-return
signature for source compatibility. New code should prefer
`selection.NewDecisionEngineChecked(policies, cfg) (*DecisionEngine, error)`,
which reports an invalid `DecisionConfig.Pareto` immediately. With the legacy
constructor, the same validation error is stored on the engine
(`initErr`) and returned by `Decide` before any state is mutated; an invalid
enabled Pareto configuration is never silently treated as disabled. Both
constructors snapshot `cfg.Pareto` so later caller mutations do not affect the
engine.

For Pareto exclusions, `ExcludedPath.Reasons` contains a single verified
dominator witness reason per excluded path (one string). The API never
guaranteed enumerating every dominator; callers should treat `Reasons` as a
non-empty explanation list, not as a complete dominator set.

Do not assume external-proxy compatibility guarantees from these helpers. The core makes no claim
about third-party engine behavior; adapters must prove that traffic actually traverses the
requested path.

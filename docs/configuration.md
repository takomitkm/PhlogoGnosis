# Configuration

Configuration is loaded from JSON into `config.Config` (see `config/config.go`). `config.Default()`
provides built-in defaults; example files are in `examples/config/`.

Top-level sections:

| Section | Purpose |
|---|---|
| `storage` | Local JSON path, retention age, and record limits |
| `scheduler` | Global/per-node/per-path limits, retries, timeout |
| `measurement` | Probe URLs, timeouts, byte/duration limits, repeat count |
| `selection` | Minimum score/samples, switch margin, confirmations, cooldown |
| `security` | Loopback/private/link-local allowances, host/CIDR allow/deny lists |
| `budget` | Daily/per-path byte budgets and window |
| `decision` | Decision policy settings |
| `power` | Optional host-reported power profile settings |

Example:

```json
{
  "core": {
    "measurement": {
      "latency_url": "http://127.0.0.1:8080/",
      "timeout_seconds": 2,
      "repeat_count": 2
    },
    "security": {
      "allow_loopback": true
    }
  }
}
```

## Decision threshold validation

Two different threshold families exist and must not be conflated:

- **Relative gain (DecisionEngine)** — `decision.min_confidence` and
  `decision.switch_margin` are fractions and must be finite and within [0,1]
  (`switch_margin` = relative improvement required to switch). Zero stays valid
  (no gate / any positive gain passes).
- **Absolute score difference (legacy node-era Selector)** — the
  `selection.*` block maps to `selection.Policy`, whose `min_score` /
  `switch_margin` are compared directly against `scoring.MultiScore` values
  (which `clamp01` normalizes into [0,1]), but `switch_margin` there is an
  *absolute* score gap (`best < current + margin`), NOT a relative gain. No
  fixed [0,1] range is imposed on it; only non-finite values are rejected,
  because a NaN would defeat every comparison (`x < y + NaN` and `x < NaN` are
  always false).

Every public entry that validates these thresholds rejects NaN explicitly (a
bare `<0 || >1` or `< current + margin` test lets NaN through because every
comparison against NaN is false) and rejects ±Inf, so a directly constructed
config/policy — not only a JSON-decoded one — is validated completely:

- `config.Config.Validate` — `decision.min_confidence`, `decision.switch_margin`
  ([0,1]); `selection.min_score`, `selection.switch_margin` (finite only; legacy
  block, not currently wired to a live decision path)
- `adapters/mihomo.Config.Validate` — `switch_margin` (relative, [0,1])
- `adapters/xray.Config.Validate` — `switch_margin` (relative, [0,1])
- `selection.DecisionConfig.Validate` — `MinConfidence`, `SwitchMargin` ([0,1])
  (also enforced by `selection.NewDecisionEngineChecked`, and by `Decide` on
  engines built with the legacy `NewDecisionEngine`)
- `selection.WorkloadPolicy.Validate` — policy-level `MinConfidence` ([0,1])
- `selection.Policy.Validate` — legacy node-era `MinScore`, `SwitchMargin`
  (finite; absolute score-difference semantics, no [0,1] bound) (also enforced
  by `selection.NewSelectorChecked`, and by `Decide` on selectors built with the
  legacy `NewSelector`)

Each layer fails closed on its own; a non-finite threshold is rejected at
whichever boundary is reached first rather than only by a downstream consumer.

Allowing loopback/private addresses should be limited to controlled local demos. Production
measurements should keep the default deny policy for non-public targets.

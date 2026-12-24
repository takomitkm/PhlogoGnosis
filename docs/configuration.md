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

`decision.min_confidence` and `decision.switch_margin` must be finite and
within [0,1]. Every public config entry that validates a decision threshold
rejects NaN explicitly (a bare `<0 || >1` range test would let NaN through
because every comparison against NaN is false) and rejects ±Inf via the range
test, so a directly constructed config — not only a JSON-decoded one — is
validated completely:

- `config.Config.Validate` — `MinConfidence`, `SwitchMargin`
- `adapters/mihomo.Config.Validate` — `SwitchMargin`
- `adapters/xray.Config.Validate` — `SwitchMargin`
- `selection.DecisionConfig.Validate` — `MinConfidence`, `SwitchMargin` (also
  enforced by `selection.NewDecisionEngineChecked`, and by `Decide` on engines
  built with the legacy `NewDecisionEngine`)
- `selection.WorkloadPolicy.Validate` — policy-level `MinConfidence`

Zero remains valid for both fields (no gate / any gain passes), and finite
in-range behavior is unchanged. Each layer fails closed on its own; a
non-finite threshold is rejected at whichever boundary is reached first rather
than only by the downstream selection engine.

Allowing loopback/private addresses should be limited to controlled local demos. Production
measurements should keep the default deny policy for non-public targets.

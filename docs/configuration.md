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

Allowing loopback/private addresses should be limited to controlled local demos. Production
measurements should keep the default deny policy for non-public targets.

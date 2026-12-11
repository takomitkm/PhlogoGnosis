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
| Selection | `selection.NewSelector`, `selection.NewDecisionEngine`, `selection.NewPolicyRegistry`, `selection.DecisionEngine.Recommend` |
| Security | `security.NewGuard`, `security.Policy` |
| Storage | `storage.NewStore` |

Commands:

| Command | Purpose |
|---|---|
| `go run ./cmd/phlogognosis-demo -local` | Embedded local direct-path demo with real sockets |
| `go run ./cmd/phlogognosis-agent -config <file>` | Selection agent helper for external proxy engines |
| `go run ./cmd/phlogo-e2e` | E2E helper; see command flags in source |

Do not assume external-proxy compatibility guarantees from these helpers. The core makes no claim
about third-party engine behavior; adapters must prove that traffic actually traverses the
requested path.

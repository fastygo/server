# AGENTS.md — fastygo/server

## Purpose
`fastygo/server` is the domain-agnostic Go core runtime for offline-first and online schema-driven backends (Entity v3). Domain packs (`fastygo/cms`, `fastygo/crm`) attach through `pkg/ports.Module` without coupling the core to any vertical.

## Repository Rules
- English-only for code, docs, tests, and commits (enforced by `scripts/push-gate.sh`).
- Push directly to `main` (no feature branches, no pull requests).
- Always run `bash scripts/push-gate.sh` before pushing. CI runs the same gate with live PostgreSQL.
- Run `bash scripts/integration.sh` with sibling `cms` and `crm` checkouts after changing public APIs.
- Incompatible exported API changes require an added or updated ADR or entries in `.project/api-breaking-changes.allow`; see README.md (API compatibility).
- Hosts must mount modules with `mount.MountModules` at startup and verify with `mount.CheckMounts`.
- Never run destructive live DB tests against production DSNs (`FASTYGO_TEST_*_DSN` + `FASTYGO_TEST_ALLOW_TRUNCATE=1` are strictly opt-in).

## Architecture & Key Packages
- `pkg/domain`: Datasets, Records, Tombstones, Snapshots, MutationBindings, IntakeEnvelopes, Jobs, Principals, Capabilities.
- `pkg/ports`: Interfaces (`Store`, `Transactor`, `Module`, `DatasetStore`, `RecordStore`, `SnapshotStore`, `MediaStore`, `JobQueue`).
- `pkg/entity`: Entity v3 JSON schema validation, strict field type checking, PII stripping, deterministic fingerprinting.
- `pkg/service`: `CoreService` (shared by REST and MCP), `WithinTx` unit-of-work, persisted `MutationBinding`s, fingerprint-keyed live model cache.
- `pkg/store/{memory,sqlstore,sqlite,postgres,factory,migrate}`: Persistence drivers and `migrate.Copy` / `migrate.Verify`.
- `pkg/httpapi` & `pkg/mcp`: `net/http` REST and JSON-RPC MCP transports (fail-closed in online mode when `BearerToken` is unset).
- `pkg/mount`: Framework mount adapter for host applications.
- `pkg/outbox`: Leased outbox dispatcher, background worker, and webhooks.
- `pkg/contract`: Golden contract tests for Entity v3, REST, OpenAPI, and MCP.

See [docs/architecture.md](docs/architecture.md), [docs/capabilities.md](docs/capabilities.md), and [docs/performance.md](docs/performance.md).

## Host Startup
Every host that serves domain modules runs this sequence before accepting traffic and stops on any error. `integration/startup_test.go` checks it end to end.

```go
if err := mount.MountModules(ctx, svc, map[string][]string{"site": {"cms"}}); err != nil {
	return err
}
if err := mount.CheckMounts(ctx, svc); err != nil {
	return err
}
svc.RequireMounts()
if _, err := mount.Mount(mux, svc, cfg); err != nil {
	return err
}
```

`mount.Mount` alone only logs a warning. A dataset created after startup must be mounted with `mount.MountModules` before its module actions run.

## Sync Modes
| Mode | Configuration | Guarantees | Limits |
| --- | --- | --- | --- |
| Mirror | `CoreService.SetSyncMode(domain.SyncMirror)` or `-sync-mode mirror`; one writer feeds the replica | Higher versions replace lower ones; identical replays are no-ops; same-version divergence is a conflict | Independent edits at different versions are overwritten |
| Offline client | Default `domain.SyncCausal` | Descendants apply; edits of different fields merge; same-field and deletion conflicts are stored with both sides; resolving a conflict propagates the resolution | Ancestry covers the last 64 states; snapshots without ancestry conflict when they would overwrite |
| Hub | Default `domain.SyncCausal` | Same as an offline client; every applied import gets the next local revision, so `ExportSnapshot(since)` relays it to other replicas | Each consumer keeps its own cursor per source store; a conflict rejects the whole import |

## Migration
`migrate.CopyAllWithOptions` and `migrate.Verify` cover datasets, bindings, records with ancestry, tombstones, and unresolved sync conflicts. Media, jobs, and idempotency keys are covered when their options are set. Migration does not copy index definitions (mounting modules recreates theirs) and `Verify` does not compare dataset names, entity model bodies, or timestamps.

## Storage Wrappers
A wrapper around a store must implement `ports.Transactor` itself or expose the wrapped store with `ports.Unwrapper`:

```go
func (w *Wrapper) Unwrap() ports.Store { return w.inner }
```

Otherwise `CoreService.Atomic` refuses multi-step business operations with `domain.ErrTransactionRequired` (ADR-0015). Optional ports such as `ports.ConflictStore`, `ports.IndexStore`, and `ports.QueryStore` are looked up on the wrapper directly, so forward them when the host uses them.

## Current Status
See `IMPLEMENTATION_STATUS.md` for what is implemented, verified, and planned.

# AGENTS.md — fastygo/server

## Purpose
`fastygo/server` is the domain-agnostic Go core runtime for offline-first and online schema-driven backends (Entity v3). Domain packs (`fastygo/cms`, `fastygo/crm`) attach through `pkg/ports.Module` without coupling the core to any vertical.

## Repository Rules
- English-only for code, docs, tests, and commits (enforced by `scripts/push-gate.sh`).
- Push directly to `main` (no feature branches, no pull requests).
- Always run `bash scripts/push-gate.sh` before pushing. CI runs the same gate with live PostgreSQL and MariaDB.
- Run `bash scripts/integration.sh` with sibling `cms` and `crm` checkouts after changing public APIs.
- Hosts must mount modules with `mount.MountModules` at startup and verify with `mount.CheckMounts`.
- Never run destructive live DB tests against production DSNs (`FASTYGO_TEST_*_DSN` + `FASTYGO_TEST_ALLOW_TRUNCATE=1` are strictly opt-in).

## Architecture & Key Packages
- `pkg/domain`: Datasets, Records, Tombstones, Snapshots, MutationBindings, IntakeEnvelopes, Jobs, Principals, Capabilities.
- `pkg/ports`: Interfaces (`Store`, `Transactor`, `Module`, `DatasetStore`, `RecordStore`, `SnapshotStore`, `MediaStore`, `JobQueue`).
- `pkg/entity`: Entity v3 JSON schema validation, strict field type checking, PII stripping, deterministic fingerprinting.
- `pkg/service`: `CoreService` (shared by REST and MCP), `WithinTx` unit-of-work, persisted `MutationBinding`s, fingerprint-keyed live model cache.
- `pkg/store/{memory,sqlstore,sqlite,postgres,mariadb,factory,migrate}`: Persistence drivers and `migrate.Copy` / `migrate.Verify`.
- `pkg/httpapi` & `pkg/mcp`: `net/http` REST and JSON-RPC MCP transports (fail-closed in online mode when `BearerToken` is unset).
- `pkg/mount`: Framework mount adapter for host applications.
- `pkg/outbox`: Leased outbox dispatcher, background worker, and webhooks.
- `pkg/contract`: Golden contract tests for Entity v3, REST, OpenAPI, and MCP.

See [docs/architecture.md](docs/architecture.md), [docs/capabilities.md](docs/capabilities.md), and [docs/performance.md](docs/performance.md).

## Current Status
See `IMPLEMENTATION_STATUS.md` for what is implemented, verified, and planned.

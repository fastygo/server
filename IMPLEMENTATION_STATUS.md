# Implementation Status — fastygo/server

## Implemented & Tested
- Core domain model (`Dataset`, `Record`, `Tombstone`, `Snapshot`, `MutationBinding`, `IntakeEnvelope`, `Job`, `Principal`).
- Entity v3 schema gate with strict field type validation (`string`, `text`, `email`, `url`, `ulid`, `date`, `datetime`, `timestamp`, `relation`, `integer`, `number`, `boolean`, `enum`, `json`) and PII field stripping.
- `ports.Transactor` (`WithinTx`) on both `memory.Store` and `sqlstore.Store` (covering records, datasets, tombstones, idempotency keys, and `JobQueue` transactional outbox).
- Ancestry-checked `ApplySnapshot` (rejects stale records in both memory and SQLite/SQL stores) and revision-aware tombstone handling (re-creating a deleted ID survives snapshot restore).
- Deep `migrate.Verify` checking dataset metadata, record payloads (`Data`), tombstones, idempotency keys, and media blobs.
- Persisted `MutationBinding`s on `Dataset` and fingerprint-keyed schema cache in `CoreService` (multi-instance safe).
- Fail-closed online auth on REST (`pkg/httpapi`) and MCP (`pkg/mcp`) when `OfflineMode: false` and `BearerToken == ""`.
- SQL drivers: pure-Go SQLite (`modernc.org/sqlite`), PostgreSQL (`pgx/v5`), MariaDB (`go-sql-driver/mysql`) sharing `pkg/store/sqlstore`.
- Dataset-scoped RBAC (`ScopedPrincipal`, read/write/admin grants) enforced in `CoreService`, REST, and MCP; PII redaction on writes and action results; `AllowedFields` enforced on intake.
- Secondary and unique record indexes (`ports.IndexStore`) with normalization and partial filters on memory and SQL drivers.
- Transactional outbox dispatcher (`pkg/outbox`) with leases, idempotency keys, backoff retries, and dead letters.
- Dataset module mounts (`MountModule`) with schema compatibility checks and write guards against generic CRUD bypass.
- Keyset pagination and filtered queries (`QueryRecords`, REST query parameters, MCP `records.query`) backed by record indexes.
- Background job worker (`outbox.Worker`) with signed webhook delivery and dead-job administration.
- Cross-handle concurrency suite (`storetest.RunConcurrencySuite`) for SQLite, PostgreSQL, and MariaDB; consistent snapshot export.
- Opt-in 100,000 record load test (`FASTYGO_LOAD_TEST=1 go test -run TestLoad100k -v ./pkg/store/factory`).
- Contract tests with golden fixtures for Entity v3, REST, OpenAPI, and MCP (`pkg/contract`).
- Shared architecture map (`docs/architecture.md`) and capability matrix (`docs/capabilities.md`).
- GitHub Actions CI with live PostgreSQL and MariaDB suites, opt-in load workflow, and cross-repo integration tests (`scripts/integration.sh`).
- Sync conflict detection: identical replays are no-ops, diverging edits at the same version are rejected and kept in `ports.ConflictStore` (`/datasets/{dataset}/conflicts`).
- Snapshot imports through `CoreService` validate every record against the active Entity v3 schema inside the import transaction.
- Monotonic record versions across delete and re-create (`Tombstone.Version`), so re-created IDs propagate through delta sync.
- `migrate.Verify` compares queued job IDs, topics, payloads, and states instead of only the queue length.
- `migrate.Verify` compares mutation bindings and tombstone versions.
- Every store requires the current record version on update; PATCH without a version is rejected.
- `CoreService.Atomic` fails closed with `ErrTransactionRequired` when the store has no `ports.Transactor`; intake retries recover on non-transactional adapters.
- Per-dataset write locking on PostgreSQL and MariaDB (`ports.WithDatasets`), with sorted lock order for multi-dataset transactions.
- Job claims use `FOR UPDATE SKIP LOCKED` on PostgreSQL and MariaDB and do not wait for data writers.
- Consistent snapshot export through a read-only `REPEATABLE READ` transaction that does not block writers.
- Opt-in HTTP API and concurrent dataset load tests (`TestLoadHTTP`, `TestLoadConcurrentDatasets`) with results in `docs/performance.md`.
- Startup check for missing module mounts (`mount.CheckMounts`, `CoreService.MissingMounts`) and opt-in enforcement with `CoreService.RequireMounts`.
- Causal sync (`domain.MergeRecord`, ADR-0020): record ancestry detects divergent branches at any version, merges edits of different fields, and records same-field and deletion conflicts. `SyncMirror` keeps version-only ordering.
- Local change cursor (ADR-0021): applied imports of records and tombstones get the next local revision, so delta exports relay them.
- Migration copies unresolved sync conflicts and record ancestry, and `migrate.Verify` compares both.
- Full REST snapshot exports are limited to one at a time by default (`httpapi.Config.MaxSnapshotExports`, ADR-0022).

## Planned / Not Yet Implemented
- Direct dependency on `go.laravel.com` runtime (standalone binary currently serves pure `net/http`; host apps mount via `pkg/mount`).
- Full conformance with the `smarty-cab/entity` reference: optional `$schema`, reference fingerprint, formats, defaults, and relation semantics.
- Repository secret `FASTYGO_CI_TOKEN` for the cross-repo integration workflow, which fails until the secret is added.

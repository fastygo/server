# ADR-0004: SQL Storage Architecture, Dialect Contracts & Cross-Driver Migration

- **Status:** Accepted
- **Date:** 2026-12-28
- **Repository:** `fastygo/server`

## Context

`fastygo/server` must support local single-binary offline execution (SQLite) as well as multi-site server deployments (PostgreSQL and MariaDB/MySQL) with zero domain hardcoding and painless migration between engines.

## Decision

### 1. Canonical Storage Model vs Optional Typed Projections

- **Canonical Source of Truth (`pkg/store/sqlstore`):** All persistence ports (`DatasetStore`, `RecordStore`, `SnapshotStore`, `MediaStore`, `JobQueue`) run through one shared `database/sql` engine backed by six canonical tables:
  `fastygo_datasets`, `fastygo_records`, `fastygo_tombstones`, `fastygo_idempotency`, `fastygo_media_blobs`, `fastygo_jobs`.
- Dynamic Entity v3 payloads live in `data_json` (`TEXT` in SQLite, `JSONB` in PostgreSQL, `LONGTEXT` in MariaDB) validated fail-closed by `pkg/entity.Gate` before any write.
- **No heavy ORM:** Static ORMs fight dynamic Entity v3 collections and obscure transaction and optimistic-locking semantics. Standard `database/sql` + a minimal `Dialect` interface keeps business logic DRY across all three engines.
- **Optional Typed SQL Projections (Starter Parity):** Starters such as `fastyrusty/starter` and `fastygo/laravel-starter` may materialize typed SQL tables via `Entity v3 Changeset` projections for reporting or legacy SQL queries. Those tables are strictly derived projections; `sqlstore` remains the portable canonical layer for `Snapshot` sync and cross-driver migration.

### 2. Transactions, Connection Pools & SQLite Pragmas

- Every write (`CreateRecord`, `UpdateRecord`, `DeleteRecord`, `DeleteDataset`, `ApplySnapshot`, `Dequeue`) executes inside an explicit `BeginTx` transaction with rollback on error.
- Optimistic concurrency checks `WHERE ... AND version = ?` and verifies `RowsAffected() > 0`, returning `domain.ErrVersionConflict` on stale writes.
- **SQLite (`modernc.org/sqlite`, zero-CGO):** `PRAGMA foreign_keys = ON`, `PRAGMA busy_timeout = 5000`, `PRAGMA journal_mode = WAL` (for file-backed DBs), and `SetMaxOpenConns(1)` to avoid `SQLITE_BUSY` under concurrent writes.
- **PostgreSQL (`pgx/v5/stdlib`) & MariaDB (`go-sql-driver/mysql`):** Configurable `sqlstore.PoolConfig` (`MaxOpenConns`, `MaxIdleConns`, `ConnMaxLifetime`), with sensible defaults (`25` max open, `5` max idle, `5m` max lifetime).
- **Dialect Safety:**
  - Composite primary keys in MariaDB stay within `191` characters total (`<= 764` bytes under `utf8mb4`), remaining safe even under legacy 767-byte InnoDB index limits.
  - All timestamps are persisted as UTC `RFC3339Nano` strings for deterministic cross-engine parity.

### 3. Verified Cross-Driver Migration (`pkg/store/migrate`)

- Migrating between any two engines (`sqlite <-> mariadb <-> postgres <-> memory`) uses `migrate.CopyAllWithOptions` + `migrate.Verify`:
  1. Copies every `Dataset` and applies its full `Snapshot` (`records` + `tombstones` + `EntityFingerprint`).
  2. Copies all content-addressed `MediaStore` blobs and verifies every `sha256` digest fail-closed.
  3. Optionally transfers `idempotency` keys and pending `JobQueue` entries.
  4. Always copies unresolved sync conflicts with both sides, and refuses a dataset whose conflicts the target cannot store.
  5. `Verify(ctx, src, dst, opts)` audits dataset counts, `EntityFingerprint`, bindings, record versions, revisions, data and ancestry, tombstones, sync conflicts, and blob digests, plus jobs and idempotency keys when selected.
  6. `Verify` does not compare index definitions (they are not copied; module mounts recreate theirs), dataset names, entity model bodies, or timestamps.
- Exposed directly in the single binary via `fastygo-server migrate --from <dsn> --to <dsn> [--verify]`.

## Consequences

- Switching a site or CRM hub from local SQLite to PostgreSQL or MariaDB (or back to offline SQLite) requires zero manual SQL dumps and is verified automatically against one shared `storetest.RunContractSuite`.

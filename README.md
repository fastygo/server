# fastygo/server

Headless, client-agnostic Go server core built for **Laravel Go + Entity v3 (`urn:smarty-cab:entity:3`) + REST API + MCP (JSON-RPC 2.0) + Schema Runtime**.

Zero UI, zero hardcoded domain collections. Importable as a Go library (embedded in SSR starters, `fastygo/cms`, or `fastygo/crm`) or runnable as a standalone single binary.

## Storage Drivers & Cross-DB Migration

Built on standard `database/sql` + a single shared `pkg/store/sqlstore` engine with thin SQL dialects:

- `pkg/store/memory` (`memory://`) — thread-safe in-memory store for unit tests and ephemeral runs
- `pkg/store/sqlite` (`sqlite:///path/to/data.db`) — pure-Go zero-CGO SQLite (`modernc.org/sqlite`, WAL + `busy_timeout`)
- `pkg/store/postgres` (`postgres://...`) — PostgreSQL via `pgx/v5/stdlib` (`JSONB`, `BYTEA`, `$1` placeholders)
- `pkg/store/mariadb` (`mariadb://...` / `mysql://...`) — MariaDB / MySQL via `go-sql-driver/mysql` (`InnoDB`, `utf8mb4`)
- `pkg/store/migrate` — portable cross-driver migration (`CopyDataset`, `CopyAll`) via versioned `Snapshot` + `FingerprintV3` verification
- `pkg/store/storetest` — shared contract test suite (`RunContractSuite`) for all drivers

## Architecture & SLOs

See [`.project/README.md`](./.project/README.md) for ADRs and SLOs.

## Verification

```bash
bash scripts/push-gate.sh
```

To run the live contract test suite against PostgreSQL or MariaDB:

```bash
FASTYGO_TEST_ALLOW_TRUNCATE=1 FASTYGO_TEST_POSTGRES_DSN="postgres://..." go test -race ./pkg/store/postgres
FASTYGO_TEST_ALLOW_TRUNCATE=1 FASTYGO_TEST_MARIADB_DSN="mariadb://user:pass@tcp(127.0.0.1:3306)/app_test" go test -race ./pkg/store/mariadb
```

## Quickstart

```bash
go run ./cmd/fastygo-server --listen 127.0.0.1:8080 --dsn sqlite://./fastygo.db --offline
```

Online mode denies access unless credentials carry dataset grants:

```bash
go run ./cmd/fastygo-server --offline=false --credentials ./credentials.json
```

`credentials.json` is an array of `{"token", "id", "grants": [{"dataset", "role": "read|write|admin", "pii"}]}`.
Alternatively set `FASTYGO_SERVER_BEARER_TOKEN` and `FASTYGO_SERVER_BEARER_GRANTS` (a JSON grants array).

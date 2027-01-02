# Implementation Status — fastygo/server

This table summarizes feature status. The [README](./README.md) describes configuration and usage, [docs/architecture.md](./docs/architecture.md) describes the design, and the [ADR index](./.project/README.md) records the decisions.

| Feature | Status | References |
| --- | --- | --- |
| Library and standalone server; host mounting through `pkg/mount` | Implemented; every host must check module mounts at startup | [ADR-0001](./.project/ADR-0001-agnostic-server-core.md), [ADR-0008](./.project/ADR-0008-module-mounts.md), [ADR-0019](./.project/ADR-0019-mount-startup-check.md) |
| Domain model and Entity v3 validation, PII stripping, PIM keys | Implemented | [ADR-0002](./.project/ADR-0002-entity-v3-datasets-and-sync.md), [ADR-0024](./.project/ADR-0024-entity-v3-pim-keys.md), [ADR-0027](./.project/ADR-0027-entity-v3-record-conformance.md) |
| Stores: memory, SQLite, PostgreSQL | Implemented; these are the only supported stores | [ADR-0004](./.project/ADR-0004-sql-storage-and-migration.md), [ADR-0032](./.project/ADR-0032-remove-mariadb.md) |
| MariaDB and MySQL storage | Removed | [ADR-0032](./.project/ADR-0032-remove-mariadb.md) |
| Transactions, per-dataset locking, indexes | Implemented | [ADR-0006](./.project/ADR-0006-record-indexes.md), [ADR-0015](./.project/ADR-0015-required-transactions.md), [ADR-0016](./.project/ADR-0016-per-dataset-locking.md) |
| Optional SQL write gate for consistent backups | Implemented for SQLite and PostgreSQL | [ADR-0034](./.project/ADR-0034-sql-write-gate.md) |
| Tenant isolation and strict tenant mode | Implemented | [ADR-0023](./.project/ADR-0023-tenant-isolation-list-query-mcp-tools-blob-streaming.md), [ADR-0028](./.project/ADR-0028-tenant-isolation-snapshots-sync-ids-chunked-blobs.md) |
| Dataset-scoped RBAC and pluggable authentication | Implemented; fails closed in online mode | [ADR-0005](./.project/ADR-0005-dataset-rbac.md), [ADR-0026](./.project/ADR-0026-authentication-port.md) |
| REST API and MCP | Implemented; see [README](./README.md#rest-and-mcp) | [ADR-0003](./.project/ADR-0003-api-mcp-and-capabilities.md), [ADR-0011](./.project/ADR-0011-contract-tests.md), [ADR-0023](./.project/ADR-0023-tenant-isolation-list-query-mcp-tools-blob-streaming.md), [ADR-0035](./.project/ADR-0035-mcp-parity-with-rest.md) |
| Filtered queries, keyset pagination, streaming record export | Implemented | [ADR-0009](./.project/ADR-0009-paginated-queries.md), [ADR-0025](./.project/ADR-0025-list-filters-and-streaming-export.md) |
| Aggregation and time buckets | Implemented as a Go-only API; not exposed by built-in REST endpoints or MCP tools | [ADR-0029](./.project/ADR-0029-sql-aggregation-and-top-n-queries.md), [ADR-0030](./.project/ADR-0030-time-bucket-grouping-system-timestamps.md) |
| Snapshots, tombstones, causal and mirror sync | Implemented | [ADR-0002](./.project/ADR-0002-entity-v3-datasets-and-sync.md), [ADR-0013](./.project/ADR-0013-sync-conflicts.md), [ADR-0014](./.project/ADR-0014-monotonic-record-versions.md), [ADR-0018](./.project/ADR-0018-snapshot-export-isolation.md), [ADR-0020](./.project/ADR-0020-causal-sync.md), [ADR-0021](./.project/ADR-0021-local-change-cursor.md) |
| Cross-driver migration and verification | Implemented, with the [migration limitations](./AGENTS.md#migration) | [ADR-0004](./.project/ADR-0004-sql-storage-and-migration.md), [ADR-0032](./.project/ADR-0032-remove-mariadb.md) |
| Transactional outbox, background jobs, webhooks | Implemented | [ADR-0007](./.project/ADR-0007-outbox-dispatcher.md), [ADR-0010](./.project/ADR-0010-job-worker.md), [ADR-0017](./.project/ADR-0017-lock-free-job-claims.md) |
| Media and chunked blob streaming | Implemented for Go hosts; no built-in HTTP upload endpoint | [ADR-0023](./.project/ADR-0023-tenant-isolation-list-query-mcp-tools-blob-streaming.md), [ADR-0028](./.project/ADR-0028-tenant-isolation-snapshots-sync-ids-chunked-blobs.md), [ADR-0033](./.project/ADR-0033-request-body-limits.md) |
| Request cancellation and timeouts | Implemented | [ADR-0031](./.project/ADR-0031-request-cancellation-and-timeouts.md) |
| Request body limits, progress-based read deadlines, snapshot concurrency limits | Implemented | [ADR-0022](./.project/ADR-0022-snapshot-export-limit.md), [ADR-0033](./.project/ADR-0033-request-body-limits.md) |
| Filter and JSON nesting limits | Implemented | [ADR-0025](./.project/ADR-0025-list-filters-and-streaming-export.md) |
| Public `pkg/requestbody` | Implemented for reuse by host applications | [ADR-0033](./.project/ADR-0033-request-body-limits.md) |
| Contract tests, cross-repository integration, load tests | Implemented | [ADR-0011](./.project/ADR-0011-contract-tests.md), [ADR-0012](./.project/ADR-0012-ci-and-integration.md) |
| CI gates: fuzzing, `govulncheck`, `apidiff` | Implemented; see [verification](./README.md#verification-and-security) and [API compatibility](./README.md#api-compatibility) | [ADR-0012](./.project/ADR-0012-ci-and-integration.md) |
| Direct dependency on `go.laravel.com` or `fastygo/auth` | Not planned; hosts mount this server and provide authentication adapters | [ADR-0026](./.project/ADR-0026-authentication-port.md) |
| UI, HTML templates, hardcoded domain collections | Not planned; see [non-goals](./.project/README.md#non-goals) | [ADR-0001](./.project/ADR-0001-agnostic-server-core.md) |

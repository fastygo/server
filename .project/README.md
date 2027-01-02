# .project — fastygo/server

Architecture Decision Records (ADRs) and Service Level Objectives (SLOs) for `fastygo/server`: the headless, client-agnostic server core built on the Go standard library, Entity v3 (`fastygo/entity`), HTTP REST API, MCP (JSON-RPC 2.0), and schema-driven runtime primitives.

## Index

| ADR | Summary |
| --- | --- |
| [ADR-0001: Agnostic Server Core & Deployment Topologies](./ADR-0001-agnostic-server-core.md) | Defines one headless, domain-agnostic Go core that runs embedded or as a single binary. |
| [ADR-0002: Entity v3 Runtime, Datasets, Snapshots & Mutation Intake](./ADR-0002-entity-v3-datasets-and-sync.md) | Stores Entity v3 datasets and synchronizes them through snapshots and mutation intake. |
| [ADR-0003: Unified API, MCP Surface & Capability Governance](./ADR-0003-api-mcp-and-capabilities.md) | Exposes one service core through REST and MCP under capability-based access control. |
| [ADR-0004: SQL Storage Architecture, Dialect Contracts & Cross-Driver Migration](./ADR-0004-sql-storage-and-migration.md) | Uses a shared SQL storage engine with driver dialects and supports migration between stores. |
| [ADR-0005: Dataset-Scoped RBAC](./ADR-0005-dataset-rbac.md) | Grants read, write, and admin roles per dataset, with separate opt-in access to PII. |
| [ADR-0006: Secondary and Unique Record Indexes](./ADR-0006-record-indexes.md) | Maintains secondary and unique record indexes transactionally with record writes. |
| [ADR-0007: Transactional Outbox Dispatcher](./ADR-0007-outbox-dispatcher.md) | Dispatches transactional outbox events through a leased job queue. |
| [ADR-0008: Dataset Module Mounts and Write Guards](./ADR-0008-module-mounts.md) | Validates schemas and installs write guards and indexes when modules mount on datasets. |
| [ADR-0009: Paginated and Filtered Queries](./ADR-0009-paginated-queries.md) | Provides keyset pagination ordered by record ID with equality filters. |
| [ADR-0010: Background Job Worker](./ADR-0010-job-worker.md) | Runs background job workers and delivers webhooks with idempotency keys and optional signatures. |
| [ADR-0011: API and Entity v3 Contract Tests](./ADR-0011-contract-tests.md) | Pins Entity v3, OpenAPI, REST, and MCP contracts with golden tests. |
| [ADR-0012: CI and Cross-Repo Integration](./ADR-0012-ci-and-integration.md) | Runs the verification gate in CI and tests domain packs together in a separate integration module. |
| [ADR-0013: Sync Conflict Detection](./ADR-0013-sync-conflicts.md) | Detects synchronization conflicts by comparing record versions and content hashes. |
| [ADR-0014: Monotonic Record Versions Across Deletes](./ADR-0014-monotonic-record-versions.md) | Keeps record versions monotonic across deletion and recreation. |
| [ADR-0015: Required Transactions for Business Operations](./ADR-0015-required-transactions.md) | Requires business operations to run inside real transactions. |
| [ADR-0016: Per-Dataset Write Locking](./ADR-0016-per-dataset-locking.md) | Locks only the declared datasets so writes to different datasets can proceed concurrently. |
| [ADR-0017: Job Claims Independent of the Writer Lock](./ADR-0017-lock-free-job-claims.md) | Claims and updates background jobs without taking the writer lock. |
| [ADR-0018: Snapshot Export at Snapshot Isolation](./ADR-0018-snapshot-export-isolation.md) | Exports snapshots from a consistent read-only transaction without blocking SQL writers. |
| [ADR-0019: Startup Check for Module Mounts](./ADR-0019-mount-startup-check.md) | Checks at startup that every required dataset module is mounted. |
| [ADR-0020: Causal Sync with Record Ancestry](./ADR-0020-causal-sync.md) | Uses record ancestry to merge independent field changes during causal synchronization. |
| [ADR-0021: Local Change Cursor for Imports](./ADR-0021-local-change-cursor.md) | Assigns imported changes local revisions so each store has a monotonic change cursor. |
| [ADR-0022: Limit Concurrent Full Snapshot Exports](./ADR-0022-snapshot-export-limit.md) | Limits the number of concurrent full snapshot exports. |
| [ADR-0023: Tenant Isolation, ListQuery, MCP Tool Providers, and Blob Streaming](./ADR-0023-tenant-isolation-list-query-mcp-tools-blob-streaming.md) | Adds tenant isolation, list queries, MCP tool providers, and blob streaming. |
| [ADR-0024: Entity v3 PIM Keys](./ADR-0024-entity-v3-pim-keys.md) | Implements Entity v3 unique keys, foreign keys, indexes, attribute sets, and variants. |
| [ADR-0025: List Filters and Streaming Export](./ADR-0025-list-filters-and-streaming-export.md) | Adds operator-based list filters and streaming record export. |
| [ADR-0026: Authentication Port](./ADR-0026-authentication-port.md) | Lets hosts plug custom authentication into REST and MCP through one interface. |
| [ADR-0027: Entity v3 Record Validation Conformance and Portable JSON](./ADR-0027-entity-v3-record-conformance.md) | Aligns record validation and portable JSON handling with Entity v3 conformance rules. |
| [ADR-0028: Tenant Isolation for Snapshots, Sync, and Conflicts; Per-Tenant Record IDs; Chunked Blob Storage](./ADR-0028-tenant-isolation-snapshots-sync-ids-chunked-blobs.md) | Extends tenant isolation to snapshots, sync, and conflicts, and stores blobs in chunks. |
| [ADR-0029: SQL-Pushed Aggregation and Top-N Queries](./ADR-0029-sql-aggregation-and-top-n-queries.md) | Pushes boolean filters, aggregations, and top-N queries into SQL. |
| [ADR-0030: Time-Bucket Grouping on System Timestamp Columns](./ADR-0030-time-bucket-grouping-system-timestamps.md) | Groups aggregations into UTC time buckets on explicitly prefixed system timestamp columns. |
| [ADR-0031: Request Cancellation and Timeouts](./ADR-0031-request-cancellation-and-timeouts.md) | Distinguishes canceled requests from timeouts in REST and MCP. |
| [ADR-0032: Remove MariaDB Support](./ADR-0032-remove-mariadb.md) | Removes MariaDB support before freeze; the supported stores are memory, SQLite, and PostgreSQL. |
| [ADR-0033: Request Body Limits](./ADR-0033-request-body-limits.md) | Limits REST, MCP, and snapshot request bodies and concurrent snapshot imports; constructors reject invalid limits. |
| [ADR-0034: SQL Write Gate for Consistent Backups](./ADR-0034-sql-write-gate.md) | Pauses writes on SQLite and PostgreSQL stores through an optional gate while reads continue. |
| [ADR-0035: MCP Parity with the REST API](./ADR-0035-mcp-parity-with-rest.md) | Adds a built-in MCP tool for every REST operation and a guard test that fails when a REST route has no MCP counterpart. |

See also [Service Level Objectives & Verification Gates](./SLO.md).

## Non-Goals

- No UI, HTML templates, CSS, frontend bundles, or client-specific localization.
- No hardcoded domain collections (`posts`, `leads`, `orders`, etc.) or site-specific routes in the core package.

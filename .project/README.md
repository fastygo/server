# .project — fastygo/server

Architecture Decision Records (ADRs) and Service Level Objectives (SLOs) for `fastygo/server`: the headless, client-agnostic server core built on Laravel Go (`fastygo/framework`), Entity v3 (`fastygo/entity`), HTTP REST API, MCP (JSON-RPC 2.0), and schema-driven runtime primitives.

## Index

- [ADR-0001: Agnostic Server Core & Deployment Topologies](./ADR-0001-agnostic-server-core.md)
- [ADR-0002: Entity v3 Runtime, Datasets, Snapshots & Mutation Intake](./ADR-0002-entity-v3-datasets-and-sync.md)
- [ADR-0003: Unified API, MCP Surface & Capability Governance](./ADR-0003-api-mcp-and-capabilities.md)
- [ADR-0004: SQL Storage, Dialect Contracts & Cross-Driver Migration](./ADR-0004-sql-storage-and-migration.md)
- [ADR-0005: Dataset-Scoped RBAC](./ADR-0005-dataset-rbac.md)
- [ADR-0006: Secondary and Unique Record Indexes](./ADR-0006-record-indexes.md)
- [ADR-0007: Transactional Outbox Dispatcher](./ADR-0007-outbox-dispatcher.md)
- [ADR-0008: Dataset Module Mounts and Write Guards](./ADR-0008-module-mounts.md)
- [ADR-0009: Paginated and Filtered Queries](./ADR-0009-paginated-queries.md)
- [ADR-0010: Background Job Worker](./ADR-0010-job-worker.md)
- [ADR-0011: API and Entity v3 Contract Tests](./ADR-0011-contract-tests.md)
- [ADR-0012: CI and Cross-Repo Integration](./ADR-0012-ci-and-integration.md)
- [ADR-0013: Sync Conflict Detection](./ADR-0013-sync-conflicts.md)
- [ADR-0014: Monotonic Record Versions Across Deletes](./ADR-0014-monotonic-record-versions.md)
- [ADR-0015: Required Transactions for Business Operations](./ADR-0015-required-transactions.md)
- [ADR-0016: Per-Dataset Write Locking](./ADR-0016-per-dataset-locking.md)
- [ADR-0017: Job Claims Independent of the Writer Lock](./ADR-0017-lock-free-job-claims.md)
- [ADR-0018: Snapshot Export at Snapshot Isolation](./ADR-0018-snapshot-export-isolation.md)
- [ADR-0019: Startup Check for Module Mounts](./ADR-0019-mount-startup-check.md)
- [ADR-0020: Causal Sync with Record Ancestry](./ADR-0020-causal-sync.md)
- [ADR-0021: Local Change Cursor for Imports](./ADR-0021-local-change-cursor.md)
- [ADR-0022: Limit Concurrent Full Snapshot Exports](./ADR-0022-snapshot-export-limit.md)
- [ADR-0029: SQL-Pushed Aggregation and Top-N Queries](./ADR-0029-sql-aggregation-and-top-n-queries.md)
- [ADR-0031: Request Cancellation and Timeouts](./ADR-0031-request-cancellation-and-timeouts.md)
- [ADR-0032: Remove MariaDB Support](./ADR-0032-remove-mariadb.md)
- [SLO: Service Level Objectives & Verification Gates](./SLO.md)

## Non-Goals

- No UI, HTML templates, CSS, frontend bundles, or client-specific localization.
- No hardcoded domain collections (`posts`, `leads`, `orders`, etc.) or site-specific routes in the core package.

# ADR-0018: Snapshot Export at Snapshot Isolation

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Exporting a snapshot took the writer lock and stalled writes for the duration of the export.

## Decision

- `ExportSnapshot` reads inside a read-only transaction.
- PostgreSQL and MariaDB use `REPEATABLE READ`; SQLite uses its own read snapshot.
- Inside an existing transaction the export reads that transaction's state.

## Consequences

- Exports are consistent and no longer block writers on PostgreSQL and MariaDB.

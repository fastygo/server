# ADR-0016: Per-Dataset Write Locking

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Every SQL write transaction locked one global row, so independent datasets queued behind each other.

## Decision

- `ports.WithDatasets` declares the datasets a transaction touches.
- On PostgreSQL and MariaDB a scoped transaction takes the global gate in shared mode and then locks one `fastygo_dataset_locks` row per dataset in sorted order.
- An unscoped transaction still takes the global gate exclusively.
- Store writes scope themselves to their dataset, and `CoreService` scopes its units of work and module actions.
- Writing a dataset outside the declared scope fails with `ErrValidation`.
- Job inserts read their own sequence number instead of `MAX(seq)`.

## Consequences

- Writes to different datasets run in parallel. SQLite keeps its single database writer.
- An action that writes several datasets must be called with all of them in `ports.WithDatasets`.

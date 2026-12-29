# ADR-0017: Job Claims Independent of the Writer Lock

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Claiming, acknowledging, and retrying jobs waited behind every data writer.

## Decision

- Queue operations run in their own transaction without the writer lock.
- PostgreSQL and MariaDB claim the next job state row with `FOR UPDATE SKIP LOCKED` under `READ COMMITTED`.
- Ack, Retry, and Requeue lock only the affected job state row.
- Enqueue stays inside the writer's transaction so outbox events remain atomic.

## Consequences

- Consumers proceed while writers hold dataset or global locks.
- SQLite still serializes queue operations with its single writer.

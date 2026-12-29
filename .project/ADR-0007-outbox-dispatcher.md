# ADR-0007: Transactional Outbox Dispatcher

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Outbox rows were written transactionally but could only be consumed by a destructive dequeue.

## Decision

- `ports.LeasedQueue` adds `Claim`, `Ack`, `Retry`, `DeadLetters`, and `Requeue`. Lease state lives in `fastygo_job_state`, so existing `fastygo_jobs` tables need no column changes.
- `CoreService.PublishEvent` writes an event with an optional idempotency key; duplicates within a dataset are ignored while the original is queued.
- `outbox.Dispatcher` claims only registered topics, acknowledges success, and retries failures with exponential backoff until `MaxAttempts`, then dead-letters the job.
- An expired lease makes the job claimable again. Stale lease holders cannot acknowledge it.

## Consequences

- Delivery is at least once; handlers must be idempotent and can use `IdempotencyKey` or `ID`.
- `Dequeue` remains for compatibility and skips leased and dead jobs.

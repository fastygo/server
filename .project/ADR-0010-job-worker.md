# ADR-0010: Background Job Worker

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Queued jobs had no process that ran them.

## Decision

- `outbox.Worker` runs the leased dispatcher on several goroutines until shutdown.
- `outbox.Webhook` delivers jobs over HTTP with an `Idempotency-Key` header and an optional HMAC signature.
- The CLI starts a worker when `--webhook` and `--webhook-topics` are set.
- Dataset admins can list and retry dead jobs through `/datasets/{dataset}/jobs/dead`.

## Consequences

- Hosts that embed the server register their own handlers on a `Dispatcher` and run a `Worker`.

# ADR-0015: Required Transactions for Business Operations

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

A store adapter that hid `ports.Transactor` made `CoreService.WithinTx` run silently without a transaction, leaving partial CRM writes.

## Decision

- `CoreService.Atomic` runs a unit of work only inside a real transaction and otherwise returns `domain.ErrTransactionRequired` (HTTP 503).
- The Transactor is looked up on every configured port and through `ports.Unwrapper`.
- `WithinTx` keeps its fallback for single-step core writes.
- Without a transaction, an intake retry completes a reserved idempotency key whose record was never written.

## Consequences

- Domain packs call `Atomic` for multi-step writes.
- Without transactions, retrying an intake whose record was deleted re-creates it.

# ADR-0034: SQL Write Gate for Consistent Backups

- **Status:** Accepted
- **Date:** 2027-01-02
- **Repository:** `fastygo/server`

## Context

One process serves an entire installation. A disaster backup copies several databases and must pause writes to all of them while keeping reads available. The host controls its own databases, but the database owned by `sqlstore` needs a first-class hook. The instance lock does not stop writes within the running process.

## Decision

- `sqlstore.WithWriteGate` accepts a `sqlstore.WriteGate`, which uses only the standard library: `Enter(ctx context.Context) (release func(), err error)`.
- The gate is configured through the new constructors `sqlstore.NewWithOptions`, `sqlite.OpenWithOptions`, `postgres.OpenWithOptions`, `postgres.OpenWithPoolOptions`, and `factory.OpenWithOptions`. Existing constructors keep their signatures, including when used as function values. `factory.OpenWithOptions` rejects SQL options for the in-memory store instead of silently ignoring them.
- The store enters the gate once, with the caller's context, before each outermost write transaction, standalone write, or migration. It waits before beginning a transaction or taking database locks.
- Nested writes join the existing transaction and do not enter the gate again. A migration holds one gate entry for all of its statements and transactions, and SQLite initialization includes enabling WAL in that entry.
- The store releases the gate with `defer` after commit or rollback, including on errors and panics.
- Attempting to enter the gate again with a context that already holds it returns `sqlstore.ErrWriteGateReentry`. `PauseGate` detects the same condition using the lease carried by the transaction context.
- With a gate configured, connections reject SQL writes that occur without a lease. Reads do not enter the gate. A tenant-scoped snapshot export on a gated store uses the requested tenant field without persisting that field inside its read-only transaction.
- A nil gate and stores created by the existing constructors do not call any gate.
- The reference `sqlstore.NewPauseGate(maxWait)` returns a `PauseGate`. `Pause` stops admitting new writes immediately and then waits for in-flight writes to finish, so a steady stream of writes cannot starve the pause. New writes wait until resume, up to `maxWait`, or until their context ends. A non-positive `maxWait` rejects writes immediately while paused. Concurrent pauses are serialized. Canceling a pause while it drains restores writes.
- The pause duration, measured from the start of blocking new writes until resume, is reported through `sqlstore.WithPauseObserver` and `PauseGate.LastPauseDuration`. No metrics dependency is added.
- A gate error is returned as `*sqlstore.WriteGateError`, which wraps `domain.ErrWritePaused` and the original cause. REST returns HTTP 503, `Retry-After: 1`, and `write_paused` (`httpapi.ErrorCodeWritePaused`). MCP returns JSON-RPC `mcp.CodeWritePaused` (-32053) with `data.reason = "write_paused"` and `Retry-After: 1`. The gate's own timeout does not wrap `context.DeadlineExceeded`.
- Cancellation and request deadlines keep the ADR-0031 mapping: 499 and 504.

## Consequences

- A host can share one gate across SQLite and PostgreSQL stores and coordinate it with its other databases to take a consistent backup.
- The pause trades write availability for consistency. Reads remain available during the pause.
- SQL writes that a host performs directly through the `*sql.DB` returned by `Store.DB()` are outside the store and remain the host's responsibility.
- Reflection and static tests fail when a new exported store method lacks coverage or a new SQL write bypasses the gated helpers. CI and Integration run the coverage and concurrency tests with the race detector on SQLite and PostgreSQL.

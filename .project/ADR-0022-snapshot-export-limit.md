# ADR-0022: Limit Concurrent Full Snapshot Exports

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Full snapshot exports are expensive. Eight parallel exports of a 10,000-record SQLite dataset reduced ordinary record reads to about 11 requests per second.

## Decision

- The REST handler runs at most `Config.MaxSnapshotExports` full snapshot exports (`since=0`) at once, one by default.
- The slot is held until the response is written. Further exports wait until a slot frees or the request is cancelled.
- Delta exports are not limited. A negative value disables the limit.

## Consequences

- Ordinary requests stay responsive during exports at the cost of lower export throughput; see `docs/performance.md`.
- The limit is per handler instance and does not apply to direct `CoreService.ExportSnapshot` calls.

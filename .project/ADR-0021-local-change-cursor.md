# ADR-0021: Local Change Cursor for Imports

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Imports kept the sender's revisions. A record imported with a revision at or below the receiver's cursor was stored but never appeared in the receiver's next delta export, so a hub did not relay it.

## Decision

- `Revision` is a per-store, per-dataset change sequence. Every record and tombstone an import applies receives the next local revision through `domain.ImportCursor`.
- Collections are imported in sorted order so the sequence is deterministic.
- Identical replays of records and versioned tombstones apply nothing and leave the cursor unchanged.
- `domain.WithPreservedRevisions` keeps incoming revisions; `migrate.CopyDataset` uses it so a copied store matches its source.

## Consequences

- `ExportSnapshot(since)` returns every local and imported change after `since`.
- Revisions are only comparable within one store. Consumers keep a cursor per source store.
- Legacy tombstones without a version are not recognized as replays after they were renumbered.

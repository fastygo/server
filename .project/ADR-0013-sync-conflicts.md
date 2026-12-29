# ADR-0013: Sync Conflict Detection

- **Status:** Amended by [ADR-0020](./ADR-0020-causal-sync.md)
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Two replicas could independently edit a record to the same version. Importing one snapshot over the other silently replaced the local edit.

## Decision

- `domain.DecideMerge` is shared by every store: an older version is rejected, a newer version is applied, and an equal version is compared by `Record.ContentHash`.
- An identical replay is a no-op that keeps the local record unchanged.
- Diverging content at the same version rejects the whole import with `*domain.SyncConflictError`, which wraps `ErrVersionConflict`.
- Conflicts are stored with both sides in `ports.ConflictStore` (table `fastygo_sync_conflicts`) after the import rolls back.
- Hosts list and resolve conflicts through `CoreService.SyncConflicts` and `ResolveSyncConflict` or `/datasets/{dataset}/conflicts`.
- `CoreService.ApplySnapshot` validates every record against the active Entity v3 schema in the same transaction as the import.

## Consequences

- The host resolves a conflict by writing the chosen content as a new version and then deleting the conflict entry.
- When a store's `ApplySnapshot` runs inside an outer transaction, the caller persists the conflicts from the returned error; `CoreService.ApplySnapshot` does this.
- `migrate.Copy` uses the store directly and copies records as stored.
- Independent edits that reached different versions are still ordered by version.

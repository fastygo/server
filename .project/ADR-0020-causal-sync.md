# ADR-0020: Causal Sync with Record Ancestry

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`
- **Amends:** [ADR-0013](./ADR-0013-sync-conflicts.md)

## Context

ADR-0013 applied any higher version. When two replicas diverged from v1 and one reached v2 while the other reached v3, importing v3 silently reverted the v2 edit.

## Decision

- Every update records the previous state (`version` and a content hash) in `domain.Ancestry.History` and stamps each changed top-level field in `Ancestry.Fields`. History keeps the latest `domain.MaxAncestry` (64) states.
- Ancestry is stored in `fastygo_record_ancestry` and travels only in snapshots and conflict entries. CRUD responses omit it.
- `domain.MergeRecord` replaces version ordering in the default `SyncCausal` mode:
  - the same state is a no-op;
  - a descendant of the local state is applied;
  - an ancestor of the local state is rejected as stale;
  - divergent branches with a common ancestor are merged field by field when they changed different fields, producing a new version that descends from both;
  - otherwise the import is rejected with a `SyncConflict` holding both sides.
- A higher version without known ancestry is a conflict.
- Tombstones keep the deleted record's ancestry. A deletion that did not see a local edit is a conflict with `remoteDeleted`. Re-created records descend from the deleted state and start a new incarnation (`Origin`); different incarnations are never field-merged.
- Resolving a conflict writes the current local record as a new version that descends from both sides, so the resolution propagates.
- `CoreService.SetSyncMode(domain.SyncMirror)` or `-sync-mode mirror` restores the version-only rule of ADR-0013 for replicas fed by one writer.

## Consequences

- Independent edits are merged or surfaced instead of being overwritten.
- If a replica is more than 64 edits behind, the common ancestor is lost and the import is treated as a conflict or as stale.
- Snapshots produced before this change carry no ancestry; importing them over existing records conflicts unless `SyncMirror` is configured.
- Replaying a snapshot that was already merged is rejected as stale.
- Field merging is per top-level field and does not run module write guards.

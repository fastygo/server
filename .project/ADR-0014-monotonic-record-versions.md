# ADR-0014: Monotonic Record Versions Across Deletes

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Re-creating a deleted ID restarted at version 1, so a replica that still held the old record rejected the new one as stale.

## Decision

- Tombstones carry the `version` of the deleted record.
- Re-creating a deleted ID starts at the tombstone version plus one.
- Versioned tombstones are ordered against records and other tombstones by version; legacy tombstones without a version keep revision ordering.
- SQL stores add the `version` column to `fastygo_tombstones` on open.

## Consequences

- A record ID's version never goes backwards, so delete and re-create propagates through delta sync.
- A tombstone does not remove a local record that was edited past the deleted version.

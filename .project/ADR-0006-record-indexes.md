# ADR-0006: Secondary and Unique Record Indexes

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Domain modules scanned whole collections to find matches and enforce uniqueness.

## Decision

- `ports.IndexStore` maintains named indexes over one or more record fields, with optional normalization, a partial `Where` filter, and uniqueness.
- SQL drivers store hashed keys in `fastygo_index_entries`, updated in the same transaction as every record write and snapshot apply. Uniqueness is backed by a database unique constraint.
- The memory driver evaluates the same `domain.IndexSpec` rules over its records.
- Indexes are declared per dataset and can be rebuilt at any time.

## Consequences

- Index definitions are derived configuration and are not part of snapshots; modules redeclare them when mounted.
- Lookups on PII fields require `pii.read`.

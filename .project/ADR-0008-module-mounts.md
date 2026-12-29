# ADR-0008: Dataset Module Mounts and Write Guards

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Generic CRUD could change workflow state or rewrite history, and incompatible profiles failed only at runtime.

## Decision

- Modules may implement `ports.DatasetModule`. `Bind` checks the dataset schema with `entity.Requirements` and returns write guards and indexes.
- `CoreService.MountModule` validates the schema, creates the indexes, and activates the guards for that dataset.
- Guards reject generic create, patch, delete, and intake writes to managed collections and fields. Only actions of the owning module may write them.
- Schema changes on a mounted dataset are revalidated. Actions of an unmounted `DatasetModule` still require a compatible schema.

## Consequences

- Mounts are process configuration: every replica mounts its modules at startup.
- Snapshot import remains an admin-only replication path and is not guarded.

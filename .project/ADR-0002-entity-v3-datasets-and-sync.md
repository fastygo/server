# ADR-0002: Entity v3 Runtime, Datasets, Snapshots & Mutation Intake

- **Status:** Accepted
- **Date:** 2026-12-28
- **Repository:** `fastygo/server`

## Context

Core data structures must work identically for single-site offline SQLite setups, online shared PostgreSQL hubs, CMS collections, and CRM pipelines without hardcoding domain tables or routes.

## Decision

### 1. Schema-Driven Entity v3 Core (Zero Hardcoded Collections)

- Every collection, field, relation, index, and constraint is declared via an **Entity v3** model (`urn:smarty-cab:entity:3`).
- An offline, fail-closed `EntityGate` validates models before activation, computes the canonical `FingerprintV3` (`3:<sha256>`), and rejects drift (`bind()` checks active DB projection against the model fingerprint).
- Schema evolution uses explicit Entity v3 `Changeset` operations (`addCollection`, `addField`, `renameField`, `relaxField`, etc.) across both **SQLite** (offline/single-node default) and **PostgreSQL** (shared/team mode).
- Dynamic record operations address collections strictly by schema name (`collection`), never by hardcoded Go structs for `leads` or `posts`.

### 2. Multi-Tenant / Multi-Site `Dataset` Isolation

- Every runtime record, media link, and mutation log is scoped by `dataset_id` (representing a site, cabinet, workspace, or project).
- Single-site deployments use a single default dataset transparently; multi-site hubs isolate sites cleanly inside one server binary and database.

### 3. Versioned `Snapshot` Envelope for Portable Backup & Sync

- Export, import, and offline-client pull/push sync use a strictly versioned JSON envelope:
  - `schemaVersion` (integer envelope version)
  - `datasetId`
  - `entityFingerprint` (`3:<sha256>`)
  - `exportedAt` (RFC 3339 UTC timestamp)
  - `cursor` / `revision` (monotonic sync watermark for delta sync)
  - `collections` (map of collection name -> validated records)
  - `tombstones` (ordered list of `{ collection, id, deletedAt, revision }` deletion markers so offline/online delta sync propagates deletes without resurrecting removed records)
- `Snapshot.Validate()` MUST run and pass completely before any database transaction begins (`Apply()` is atomic).

### 4. Two Explicit Sync Modes: Same-Dataset Mirror vs Cross-Dataset Intake

- **Mode A — Same-Dataset Mirror Sync:** 1:1 replication of a single `Dataset` (e.g. site server <-> offline client). Enforces strict fail-closed `entityFingerprint` (`3:<sha256>`) equality, monotonic `revision` cursors, optimistic `version` conflict checks, and `tombstones` propagation.
- **Mode B — Cross-Dataset Intake (`MutationBinding` & `IntakeEnvelope`):** heterogeneous sites with distinct Entity v3 schemas (`posts`, `orders`, `tickets`) push or project inquiries into a target CRM/hub dataset through declarative `MutationBinding` or `IntakeEnvelope { sourceDatasetId, sourceCollection, idempotencyKey, payload }`, validated fail-closed against the target dataset's intake schema without requiring identical site-wide fingerprints.

## Consequences

- Zero hardcoded domain routes (such as `/api/v1/leads`) inside `fastygo/server`.
- Offline SQLite clients and online PostgreSQL hubs exchange data safely because schema identity (`3:<sha256>`) is verified on every sync.

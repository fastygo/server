# ADR-0028: Tenant Isolation for Snapshots, Sync, and Conflicts; Per-Tenant Record IDs; Chunked Blob Storage

- Status: Accepted
- Date: 2027-01-01

## Context

ADR-0023 scoped record reads, lists, queries, and writes by tenant, but left three production gaps:

1. Snapshot export and apply, sync, and conflict listing were dataset-level paths and were not tenant-filtered. A tenant principal with snapshot capabilities could read other tenants' records and tombstones, and a snapshot tombstone could delete another tenant's record.
2. Record IDs were unique per collection across all tenants. Creating an ID that another tenant already used returned `domain.ErrDuplicate` (hidden as `domain.ErrNotFound` for tenant principals), so one tenant could block or probe IDs of another.
3. The SQL drivers stored each blob as one BLOB, BYTEA, or LONGBLOB value bound through `database/sql`, so streaming blob reads and writes still buffered the whole blob in memory. This limited media backup.

## Decision

### Snapshots, sync, and conflicts

- `CoreService.ExportSnapshot`, `ApplySnapshot`, `SyncConflicts`, and `ResolveSyncConflict` attach the caller's tenant scope to the context, as record operations already do.
- A tenant export contains only records visible to that tenant and only tombstones whose deleted record belonged to that tenant. Tombstones now keep the deleted record body (`fastygo_tombstones.data_json`) so their tenant can be determined. Tombstones written before this change have no body and are omitted from tenant exports; unscoped exports are unchanged. Tombstones of shared collections are included for every tenant.
- A tenant snapshot apply stamps the tenant field on imported records. An imported record or tombstone whose ID is owned by another tenant is rejected with `domain.ErrNotFound` and changes nothing. An imported record that names another tenant is rejected with `domain.ErrValidation`.
- Conflict listing and resolution show a tenant only conflicts of its own records. Resolving another tenant's conflict returns `domain.ErrNotFound`.
- Principals without a tenant keep dataset-level behavior.

### Per-tenant record IDs

- A record ID is unique within its tenant, not within the collection. Two tenants may store the same ID, and concurrent creates of the same new ID by two tenants both succeed.
- The physical primary key `(dataset_id, collection, id)` is unchanged. `id` becomes a storage ID: it equals the public ID for the first row that uses that ID, and a generated `~` plus 24 hex digits for a later row of another tenant with the same public ID. New nullable/defaulted columns `public_id` and `tenant_key` are added to `fastygo_records` and `fastygo_tombstones`, with an index on `(dataset_id, collection, public_id)`. Tombstones, ancestry, index entries, and conflicts reference the storage ID and are mapped back to the public ID on output.
- The upgrade is additive and idempotent: existing rows get `public_id = id`, so databases written by earlier versions keep their IDs and remain readable.
- The tenant field of each collection is learned from tenant-scoped calls and remembered in `fastygo_tenant_fields`, so later unscoped writes compute the same tenant key. When the tenant field of a collection is unknown, ID uniqueness stays collection-wide.
- A duplicate ID inside the same tenant still returns `domain.ErrDuplicate`.
- An unscoped lookup by an ID that several tenants use is ambiguous and returns `domain.ErrValidation`.
- Unique logical indexes on field values stay global. Per-tenant uniqueness of a field value is declared with `uniqueWith: ["tenant_id"]` (ADR-0024).
- The memory store mirrors the same rules.

### Chunked blobs

- SQL drivers store new blobs in `fastygo_media_chunks` (digest, seq, data) in chunks of `sqlstore.BlobChunkBytes` (1 MiB).
- `PutBlobStream` spools the input to a temporary file while hashing it and enforcing `SetMaxBlobBytes`, then writes the chunks in one transaction. Memory use does not grow with the blob size.
- `OpenBlob` reads one chunk at a time. Blobs written by earlier versions in the single data column are read in slices with `substr`/`substring`, so they stay readable without loading the whole value.
- `GetBlob` keeps its `[]byte` signature and therefore still returns the whole blob in memory. Callers that handle large media should use `ports.BlobStreamStore`.
- The memory store keeps blobs in memory, as an in-memory store must.

## Consequences

- Tenant principals may be granted snapshot capabilities without exposing other tenants' snapshot, sync, or conflict data. This supersedes the ADR-0023 consequence that these paths are not tenant-filtered.
- **Behavior change:** creating a record whose ID exists only in another tenant now succeeds instead of returning `domain.ErrNotFound`. Clients that relied on collection-wide ID uniqueness across tenants must not do so.
- **Behavior change:** an unscoped read, update, or delete by an ID shared by several tenants returns `domain.ErrValidation` instead of picking one row.
- No public Go signature changed. `FingerprintV3` is unchanged. Schema changes are additive columns and tables created on open.
- MariaDB limits one chunk, not one blob, to `max_allowed_packet`.

## Verification on PostgreSQL 17

- `TestPostgresTenantUpgrade` restores a frozen schema and data fixture written by the version before this change (`d206056`) into a private schema, with live records, recreated records, tombstones, and sync conflicts in two tenants, plus a legacy blob. Opening the database twice preserves the original data. The test checks per-tenant reuse of live and deleted IDs, rejection of duplicates within one tenant, isolation of record access, snapshots, incremental exports and conflicts, and persistence of the new mappings after reopening.
- `TestPostgresBlobStreamingMemory` measures a 64 MiB blob (67,108,864 bytes), sampling `runtime.MemStats.HeapAlloc` every millisecond after an initial GC. On PostgreSQL 17.12 with go1.27.5 and default GC settings, without the race detector, the first of three runs measured:

  | Operation | Peak Go heap | Increase over baseline |
  | --- | --- | --- |
  | Write a chunked blob | 7.77 MiB | 7.07 MiB |
  | Read a chunked blob | 19.79 MiB | 19.07 MiB |
  | Read a legacy single-column blob | 18.79 MiB | 12.06 MiB |

  Across the three runs, the highest peak was 19.81 MiB. Additional runs with 16 MiB and 128 MiB blobs showed the same read peak of about 19.8 MiB, so memory does not grow with the blob size. Reading uses more heap than on SQLite (about 7 MB previously reported) because pgx and `database/sql` copy each chunk and uncollected chunks accumulate until garbage collection. The CI test fails if an operation increases the heap by 32 MiB or more. These numbers cover the Go process only, not the PostgreSQL server.
- Both tests run explicitly in the existing CI `gate` job, which provides PostgreSQL 17, and CI fails if either test is skipped.
- MariaDB is also a supported driver. A one-off local check on MariaDB 11.8 upgraded data written by `d206056` and passed the same tenant isolation and per-tenant ID checks. MariaDB upgrade and 64 MiB memory tests are not separately added to CI.

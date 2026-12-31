# fastygo Architecture

`fastygo/server` is the shared core. `fastygo/cms` and `fastygo/crm` are domain packs that depend on the core and never on each other. A host application wires them together.

```mermaid
flowchart TD
  Host[Host application] --> Mount[pkg/mount]
  Mount --> REST[pkg/httpapi]
  REST --> MCP[pkg/mcp]
  REST --> Core[pkg/service CoreService]
  MCP --> Core
  Auth[fastygo/auth] -. implements authenticator .-> REST
  CMS[fastygo/cms] --> Core
  CRM[fastygo/crm] --> Core
  Core --> Entity[pkg/entity]
  Core --> Ports[pkg/ports]
  Store[pkg/store/*] -. implements .-> Ports
  Outbox[pkg/outbox] --> Ports
  Ports --> Domain[pkg/domain]
```

## Repositories

| Repository | Responsibility | Configuration |
| --- | --- | --- |
| `fastygo/server` | Datasets, records, schema validation, authorization, transactions, indexes, snapshots, intake, jobs, REST and MCP | Entity v3 model per dataset |
| `fastygo/cms` | Content lifecycle, revisions, rollback, slugs, redirects, navigation | `cms.ContentProfile` |
| `fastygo/crm` | Intake promotion, deduplication, pipelines, stage transitions, timeline, stale scans | `crm.WorkflowProfile` and `crm.Pipeline` |

## Core layers

| Package | Role |
| --- | --- |
| `pkg/domain` | Value types, errors, principals, grants, index and query specifications |
| `pkg/ports` | Interfaces for storage, queues, and modules |
| `pkg/entity` | Entity v3 projection, validation, PII stripping, fingerprint, requirements |
| `pkg/service` | `CoreService`: authorization, validation, guards, transactions, module dispatch |
| `pkg/store` | Memory, SQLite, PostgreSQL, and MariaDB stores; migration; shared store suites |
| `pkg/outbox` | Leased dispatcher, background worker, signed webhooks |
| `pkg/httpapi`, `pkg/mcp` | Transports that authenticate and call `CoreService` |
| `pkg/mount` | Attaches the handler to a host router and mounts modules on datasets |
| `pkg/contract` | Golden contract tests for Entity v3, REST, OpenAPI, and MCP |

## Authentication

`pkg/httpapi` defines `Authenticator.Authenticate(*http.Request) (domain.Principal, error)`. The default is `httpapi.StaticTokens(cfg)`, which uses a separate restricted variant for `/mcp` unless the credential grants full MCP access. `httpapi.WithAuthenticator` replaces it for REST and `/mcp`, and `mount.Mount` forwards that option. A standalone MCP handler uses `httpapi.PrincipalFunc(a)` or `mcp.WithAuthenticator(a)`. A configured custom authenticator has no fallback. The returned principal, including one wrapped with `domain.WithTenant`, goes to `CoreService`, which enforces capabilities and tenancy.

`fastygo/auth` will implement this port and depends on `fastygo/server`; the server does not import `fastygo/auth` or `go.laravel.com`. API key generation (256-bit), prefix lookup, constant-time verification and explicit `pii.read` grants for those keys belong to `fastygo/auth`. See [ADR-0026](../.project/ADR-0026-authentication-port.md).

## Write path

1. The transport resolves a principal through `httpapi.Authenticator` (by default, static bearer credentials).
2. `CoreService` checks the capability on the target dataset.
3. The record is validated against the cached Entity v3 model.
4. Generic writes pass the write guards of every module mounted on that dataset.
5. Records, index entries, idempotency keys, and outbox jobs commit in one `WithinTx`.
6. `outbox.Worker` later delivers jobs at least once.

## Tenant isolation

A principal wrapped with `domain.WithTenant` is scoped by default on every collection through the `tenant_id` data field. `CoreService.SetTenantField("")` makes only collections registered with `SetCollectionTenantField` tenant-scoped. `CoreService.SetCollectionShared(datasetID, collection)` and `CoreService.SetCollectionTenantField(datasetID, collection, "")` mark one collection as shared. Shared collections skip tenant filtering, stamping, and patch checks in REST and MCP, while capabilities and PII rules remain. See [ADR-0023](../.project/ADR-0023-tenant-isolation-list-query-mcp-tools-blob-streaming.md).

Strict tenant mode is off by default. Enable it with `CoreService.SetTenantStrict(true)` (or `domain.TenantScope.Strict`) and disable the default tenant field with `SetTenantField("")`. Tenant principals then receive `domain.ErrTenantUnconfigured` for any collection that is neither registered with a tenant field nor explicitly shared. The service and the stores enforce this for REST, MCP, and module actions. `CoreService.LookupIndex` applies the calling principal's tenant scope itself.

## Module integration

1. Create the module with its profile and register it with `CoreService.RegisterModule`.
2. Mount it on each dataset with `mount.MountModules` at startup. Mounting checks schema compatibility, creates indexes, and enables write guards.
3. Mounts live in process memory, so every instance must mount on startup. Call `mount.CheckMounts` and `CoreService.RequireMounts` before serving; `mount.Mount` warns about missing mounts. Unmounted modules scan whole collections and have no write guards. Snapshot import bypasses guards.
4. Modules change data inside `CoreService.Atomic`, which refuses to run without a transactional store, and emit events with `CoreService.PublishEvent`.

## Sync

Snapshots and deltas replicate one dataset between replicas. Snapshot records carry their ancestry. An identical replay is ignored, a descendant replaces the local record, and an ancestor is rejected as stale. Divergent edits of different fields are merged into a new version; other divergent edits and divergent deletions are rejected and stored as sync conflicts. Resolving a conflict makes the local record the successor of both sides. `CoreService.SetSyncMode(domain.SyncMirror)` switches to version-only ordering for single-writer mirrors. `CoreService.ApplySnapshot` validates every imported record against the active schema before committing. Re-creating a deleted ID continues its version sequence. Every applied import gets the next local revision, so a hub's delta exports relay imported changes; consumers keep one cursor per source store. The REST handler runs one full snapshot export at a time by default.

## Storage

SQL drivers share `pkg/store/sqlstore`. Writers are serialized per dataset. A transaction that declares no datasets with `ports.WithDatasets` locks the whole database. Job consumers claim rows with `SKIP LOCKED` outside that lock, and snapshot exports read a consistent database snapshot. PostgreSQL and MariaDB support several processes on one database. MariaDB record IDs are case-insensitive and limited to 63 characters.

`migrate.CopyAllWithOptions` copies datasets, records, tombstones, and unresolved sync conflicts, plus media, jobs, and idempotency keys when selected. `migrate.Verify` compares those. It does not compare index definitions, which are not copied, nor dataset names, entity model bodies, or timestamps.

See [capabilities](capabilities.md) for supported features and permissions, and [performance](performance.md) for measurements.

## Entity v3 PIM keys

`pkg/entity` parses `uniqueWith`, `attributeSets`, `attributeSetField`, `attributesField` and `variantAxes`. `uniqueWith` becomes a unique logical index whose name matches the upstream index name `entity_idx_` plus 24 hex digits. Records are JSON, so this is not a per-collection SQL table. A null or missing key part does not conflict. An empty string is a value and conflicts, for `uniqueWith` and for all explicitly declared unique indexes. Previously, declared unique indexes skipped empty strings; this breaking change applies to the shared `IndexSpec` key encoding. On SQL startup, a one-time migration backfills existing indexes and fails if legacy data contains newly conflicting duplicates. Attribute objects are validated against the selected attribute set on create and patch. `Collection.VariantAxes` is read-only metadata. `entity.ReferenceFingerprintV3` follows the upstream canonical fingerprint; the fingerprint stored on a dataset stays the ADR-0011 projection and is unchanged when the new keys are absent. Per-tenant uniqueness is `uniqueWith: ["tenant_id"]`. See [ADR-0024](../.project/ADR-0024-entity-v3-pim-keys.md).

## List filters and streaming export

`domain.ListQuery` keeps equality filters in `Filters`. Contains, in, hasAny and range predicates live in `Predicates` and are decoded from the `filters` array by `domain.DecodeListQuery`, so the historical equality JSON is unchanged. Stores apply the predicates before ID-ordered cursor pagination. SQL field names are checked against `^[A-Za-z][A-Za-z0-9_-]{0,63}$` and values are bound parameters. Contains escapes LIKE wildcards and lowercases with Unicode rules; SQLite uses `fastygo_lower` because its built-in lowercasing is ASCII-only. `yo` is not folded to `ye`. Range is inclusive on `from` and exclusive on `to`. Filtering a PII field requires `pii.read`. `StreamRecords` pages with a batch size of 100. See [ADR-0025](../.project/ADR-0025-list-filters-and-streaming-export.md).

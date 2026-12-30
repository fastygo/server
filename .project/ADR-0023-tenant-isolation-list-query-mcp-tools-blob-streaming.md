# ADR-0023: Tenant Isolation, ListQuery, MCP Tool Providers, and Blob Streaming

- **Status:** Accepted
- **Date:** 2026-12-30
- **Repository:** `fastygo/server`

## Context

Downstream hosts such as `fastygo/core` isolate tenants themselves: they check records before module actions, inject tenant filters into MCP `records.query`, and post-filter MCP `records.list` responses. They also wrap MCP to add tools such as trash and media, and cannot delete blobs because `ports.MediaStore` has no delete operation.

## Decision

### Tenant isolation

- A principal is tenant-scoped when it implements `domain.TenantAware` (`TenantID() string`) and returns a non-empty ID. `domain.WithTenant(p, tenantID)` wraps any principal, including dataset-scoped principals, and keeps its capabilities and per-dataset grants. Existing constructors are unchanged and produce principals without a tenant.
- The tenant is a field inside the record's Entity v3 `data`, not a new SQL column. This matches hosts that already store the tenant in a schema field such as `team_id`, and it leaves the Entity v3 contract and its fingerprint untouched.
- `CoreService.SetTenantField(field)` sets the default field (`tenant_id` by default). `CoreService.SetCollectionTenantField(datasetID, collection, field)` designates the field per dataset and collection.
- The service copies the principal tenant into the context with `domain.WithTenantScope`. Stores read `domain.TenantScopeFrom(ctx)` and add the predicate in SQL (`jsonEquals` on the tenant field) to get, list, query, index lookup, update, and delete. A record of another tenant, or without the tenant field, is reported with the same `domain.ErrNotFound` as a missing record.
- Creates and intake submissions under a tenant scope are stamped with the tenant. A payload that names a different tenant is rejected with `domain.ErrValidation`.
- `PatchRecord` rejects a patch that contains the tenant field. Stores also reject `UpdateRecord` under a tenant scope when the tenant field value changes.
- `ExecuteAction` binds the tenant scope to the action context, so module code that reads through the service or the store with that context is scoped too.
- The memory store applies the same rules in process, so the shared contract suite covers memory, SQLite, PostgreSQL, and MariaDB.

### Shared collections

- `CoreService.SetTenantField("")` disables the default tenant field. Only collections registered with a non-empty field through `SetCollectionTenantField` are tenant-scoped; all other collections are shared. Calling `SetTenantField` later with a non-empty field restores the default.
- `CoreService.SetCollectionShared(datasetID, collection)` and `CoreService.SetCollectionTenantField(datasetID, collection, "")` both mark one collection of one dataset as shared, while other collections keep the default field. The last call for a collection wins.
- Shared collections are read without a tenant filter, including list, `ListRecordsQuery`, query, index lookup, and MCP paths. Creates and intake are not stamped, and patches and store updates are not tenant-checked. The same behavior applies to memory, SQLite, PostgreSQL, and MariaDB. Capabilities and PII rules are unchanged.
- In `domain.TenantScope`, an empty value in `Fields` marks a collection as shared, and `DisableDefaultField` shares every collection without an override. `FieldFor` then returns `""`. The zero value keeps the original behavior: every collection uses `tenant_id`.
- Until this change both setters rejected an empty field, so existing service configuration is unaffected.

### Strict tenant mode

- `CoreService.SetTenantStrict(strict bool)` enables or disables fail-closed tenant mode. It is off by default, which preserves the existing behavior.
- `domain.TenantScope.Strict` carries the same setting in the context. `TenantScope.CheckCollection` and `domain.CheckTenantCollection` report whether a collection is accessible.
- When strict mode is on and the default field is disabled, a tenant principal may access only collections with a registered tenant field and collections explicitly marked as shared. Any other collection returns `domain.ErrTenantUnconfigured`, wrapped with the dataset and collection names.
- A non-empty default tenant field, including the initial `tenant_id`, applies to every collection without an override, so those collections are considered configured and remain isolated.
- The service checks reads, lists, queries, index lookups, creates, intake, patches, and deletes. The memory and SQL stores repeat the check, which also covers module actions that use the store directly with the action context.
- MCP returns a JSON-RPC error (-32000) with `data.reason = "tenant_unconfigured"` and no result. REST returns HTTP 403.
- Principals without a tenant are unaffected unless the context already carries a tenant scope, as inside a module action.
- `CoreService.LookupIndex` attaches the principal's tenant scope itself, like the other record methods, independently of strict mode.

### ListQuery

- `domain.ListQuery{Filters []domain.Eq, Cursor, Limit}` selects records by equality filters. A zero limit returns every matching record, which lets `ListRecords` keep its "return all" behavior.
- `ports.RecordLister.ListRecordsQuery` is implemented by the SQL and memory drivers on top of the existing page query, so filters and the tenant predicate run in SQL before pagination.
- `CoreService.ListRecordsQuery` validates filter fields and PII rules like `QueryRecords`. `ListRecords` delegates to it when the caller is tenant-scoped and the store implements `RecordLister`.
- MCP `records.list` accepts optional `filters`, `limit`, and `cursor`. Without them the response keeps its previous shape. The REST list endpoint already accepts `filter.<field>`, `limit`, and `cursor`, and now serves them through `ListRecordsQuery` with the same response.

### MCP tool providers

- `mcp.NewHandler` accepts variadic `mcp.Option` values. `mcp.WithTools(provider)` registers a `mcp.ToolProvider`.
- A provider declares `RequiredCaps` per tool. The handler checks them before `Call`. A tool without declared capabilities requires `actions.execute`; `pii.read` is never implied.
- `tools/list` merges built-in, module, and provider tools. A provider tool name that collides with a built-in, module, or other provider tool is a construction error.
- `NewHandler` keeps its return type. It stores the construction error, exposed by `Handler.Err()`, and answers every request with HTTP 500 and JSON-RPC `-32603`. `mcp.NewHandlerWithTools` returns the error directly.
- Module tools registered after the handler is built are not rechecked for collisions.

### Blob deletion and streaming

- `ports.BlobStreamStore` adds `PutBlobStream(ctx, io.Reader) (digest string, size int64, err error)`, `OpenBlob(ctx, digest) (io.ReadCloser, error)`, and idempotent `DeleteBlob(ctx, digest) error`. It is a separate optional interface so existing `MediaStore` implementations keep compiling.
- The sha256 digest is computed while reading. `PutBlob` is a thin wrapper over `PutBlobStream`.
- Limit: blobs live in a BLOB (SQLite), BYTEA (PostgreSQL), or LONGBLOB (MariaDB) column bound as one parameter through `database/sql`. The SQL drivers therefore buffer each blob in memory when writing and when opening it. `SetMaxBlobBytes(n)` on each driver caps the accepted size and returns `domain.ErrBlobTooLarge`; the default is no limit, as before. MariaDB also limits a blob to its `max_allowed_packet` (16 MiB by default), so the 40 MB contract case falls back to 8 MB when the server reports that limit.
- `migrate.CopyMedia` and media verification stream through `BlobStreamStore` when both stores implement it, and fall back to `[]byte` otherwise.

## Consequences

- All changes are additive. Existing method signatures and constructors are unchanged.
- Snapshot export and apply, sync, and conflict listing are dataset-level replication paths and are not tenant-filtered. Tenant principals must not be granted snapshot capabilities.
- Creating a record whose ID exists in another tenant still returns `domain.ErrDuplicate`, which reveals that the ID is taken.
- Unique indexes stay global to the dataset and collection, not per tenant.
- Hosts adopt store-level tenancy by wrapping their principals with `domain.WithTenant` and configuring the tenant field.

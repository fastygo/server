# fastygo/server

Headless, client-agnostic Go server core built for **Laravel Go + Entity v3 (`urn:smarty-cab:entity:3`) + REST API + MCP (JSON-RPC 2.0) + Schema Runtime**.

Zero UI, zero hardcoded domain collections. Importable as a Go library (embedded in SSR starters, `fastygo/cms`, or `fastygo/crm`) or runnable as a standalone single binary.

## Go version

The minimum supported version, declared in [go.mod](./go.mod), is **Go 1.26.0** because the dependencies require it:

- `modernc.org/sqlite` v1.64.0, the SQLite driver, and its dependencies `modernc.org/libc` v1.83.6 and `golang.org/x/sys` v0.51.0 declare `go 1.26.0`.
- `golang.org/x/sync` v0.25.0 and `golang.org/x/text` v0.45.0, indirect dependencies of the module, also declare `go 1.26.0`. The PostgreSQL driver `github.com/jackc/pgx/v5` v5.14.1 itself requires Go 1.25.0.

The server's own production code needs Go 1.23 (`maps.Keys`, `slices.Sorted`), and its tests need Go 1.24 (`slog.DiscardHandler`). HTTP read deadlines use `http.ResponseController`, available since Go 1.20.

The `toolchain go1.27.5` line selects a consistent toolchain for development and the main CI gates. It applies only when this repository is the main module and does not raise the minimum version for consumers. The [CI workflow](./.github/workflows/ci.yml) builds and tests on both the minimum version and the latest stable Go.

See [IMPLEMENTATION_STATUS.md](./IMPLEMENTATION_STATUS.md) for a short feature status table.

## REST and MCP

The REST API is served under `/api/v1` by default; the standalone binary changes this prefix with `-base-path`. It covers datasets and schemas, record CRUD, indexes, snapshot export and import, sync conflicts, mutation intake, module actions, and dead jobs. The protected endpoint `GET /api/v1/openapi.yaml` serves the OpenAPI description. Health and readiness checks are available at `/healthz` and `/readyz`.

`POST /mcp` exposes MCP over JSON-RPC 2.0. The built-in tools cover every REST operation: `capabilities`, `openapi.get`, `datasets.list`, `datasets.create`, `datasets.set_schema`, `records.list`, `records.query`, `records.create`, `records.get`, `records.patch`, `records.delete`, `indexes.ensure`, `snapshots.export`, `snapshots.apply`, `sync.conflicts`, `sync.resolve`, `jobs.dead`, `jobs.retry`, `intake.submit`, and `actions.execute`; modules and hosts can add tools. Each tool calls the same `CoreService` method as its REST route, with the same principal, capability checks, and tenant scoping. `snapshots.apply` and full `snapshots.export` calls share the REST snapshot concurrency slots. Every MCP request is bounded by `MaxRequestBytes` (default 1 MiB), so larger snapshots must be imported through REST, and `snapshots.apply` also enforces `MaxSnapshotBytes`. A guard test fails when a REST route has no MCP counterpart. See [ADR-0035](./.project/ADR-0035-mcp-parity-with-rest.md). Media blobs and aggregation are available through the Go API only. See [ADR-0003](./.project/ADR-0003-api-mcp-and-capabilities.md) and the [capability matrix](./docs/capabilities.md).

## Storage Drivers & Cross-DB Migration

Built on standard `database/sql` + a single shared `pkg/store/sqlstore` engine with thin SQL dialects:

- `pkg/store/memory` (`memory://`) — thread-safe in-memory store for unit tests and ephemeral runs
- `pkg/store/sqlite` (`sqlite:///path/to/data.db`) — pure-Go zero-CGO SQLite (`modernc.org/sqlite`, WAL + `busy_timeout`)
- `pkg/store/postgres` (`postgres://...`) — PostgreSQL via `pgx/v5/stdlib` (`JSONB`, `BYTEA`, `$1` placeholders)
- `pkg/store/migrate` — portable cross-driver migration (`CopyDataset`, `CopyAll`, `CopyAllWithOptions`, `Verify`) via versioned snapshots; see [AGENTS.md](./AGENTS.md#migration) for migration coverage and limitations
- `pkg/store/storetest` — shared contract test suite (`RunContractSuite`) for all drivers

The supported stores are memory, SQLite, and PostgreSQL. See [ADR-0032](./.project/ADR-0032-remove-mariadb.md).

## Tenant Isolation

Wrap a principal with `domain.WithTenant(p, tenantID)` to scope its record access to one tenant. By default every collection is scoped by its `tenant_id` data field. Configure tenants before serving requests.

```go
func (s *CoreService) SetTenantField(field string) error
func (s *CoreService) SetCollectionTenantField(datasetID, collection, field string) error
func (s *CoreService) SetCollectionShared(datasetID, collection string) error
```

- `SetTenantField(field)` changes the default tenant field. `SetTenantField("")` disables it: only collections registered with `SetCollectionTenantField` are tenant-scoped, and every other collection is shared.
- `SetCollectionTenantField(datasetID, collection, field)` sets the tenant field of one collection in one dataset. `SetCollectionTenantField(datasetID, collection, "")` marks that collection as shared.
- `SetCollectionShared(datasetID, collection)` also marks the collection as shared. The two forms are equivalent, and the last call for a collection wins.

Opt in only the tenant-scoped collections:

```go
svc.SetTenantField("")
svc.SetCollectionTenantField("crm", "deals", "tenant_id")
```

Or keep the default and share individual collections:

```go
svc.SetCollectionShared("crm", "contacts")
svc.SetCollectionTenantField("crm", "audit_log", "")
```

Shared collections are never filtered or stamped by tenant, and their patches may change any field allowed by the schema. This applies to REST, service calls, module actions, and MCP. Capabilities and PII rules still apply. See [ADR-0023](./.project/ADR-0023-tenant-isolation-list-query-mcp-tools-blob-streaming.md).

Snapshot export and apply, sync, and conflict listing are tenant-filtered as well, and record IDs are unique per tenant, so two tenants may use the same ID. SQL drivers store blobs in 1 MiB chunks, so `PutBlobStream` and `OpenBlob` no longer buffer a whole blob in memory. See [ADR-0028](./.project/ADR-0028-tenant-isolation-snapshots-sync-ids-chunked-blobs.md).

### Strict tenant mode

```go
func (s *CoreService) SetTenantStrict(strict bool)
```

Strict mode is off by default. Enable it together with a disabled default tenant field to make every collection require an explicit configuration:

```go
svc.SetTenantField("")
svc.SetCollectionTenantField("crm", "deals", "tenant_id")
svc.SetCollectionShared("crm", "contacts")
svc.SetTenantStrict(true)
```

A tenant principal accessing any other collection gets `domain.ErrTenantUnconfigured`, with the dataset and collection names. REST returns 403, and MCP returns a JSON-RPC error with `data.reason = "tenant_unconfigured"`. Principals without a tenant are unaffected. A non-empty default tenant field, including the initial `tenant_id`, still configures every collection without an override.

## Request cancellation and timeouts

Errors wrapping `context.Canceled`, and errors on a request whose context was canceled by the client, return `httpapi.StatusClientClosedRequest` (499) without logging an error. REST writes no body for 499; neither does MCP when the client disconnected. If only an internal MCP operation was canceled and the client is still connected, MCP returns 499 with JSON-RPC error `mcp.CodeRequestCanceled` (-32008) and `data.reason = "request_canceled"`.

`context.DeadlineExceeded`, or a failed request whose context deadline expired, returns HTTP 504. REST responds with `{"error":"gateway_timeout"}` (`httpapi.ErrorCodeGatewayTimeout`). MCP returns JSON-RPC error `mcp.CodeDeadlineExceeded` (-32054) with `data.reason = "gateway_timeout"`. Requests that are already canceled or expired are rejected before they run.

Hosts can use `httpapi.ClassifyError(ctx, err)` to obtain the status and `httpapi.WriteError` on their own routes. Errors are logged with `slog.Default()`: cancellations at debug level, deadlines at info level, and unknown internal errors at error level. Use `httpapi.WithLogger` (REST and its embedded MCP handler) or `mcp.WithLogger` to set another logger. See [ADR-0031](./.project/ADR-0031-request-cancellation-and-timeouts.md).

## Pausing SQL writes for backups

Pass the same `sqlstore.WriteGate` to every SQL store to pause writes while taking a consistent backup:

```go
gate := sqlstore.NewPauseGate(5*time.Second,
    sqlstore.WithPauseObserver(func(d time.Duration) {
        // Record the pause duration in the host's metrics.
    }))
st, err := sqlite.OpenWithOptions(ctx, "data.db", sqlstore.WithWriteGate(gate))
// Also available: postgres.OpenWithOptions, postgres.OpenWithPoolOptions,
// sqlstore.NewWithOptions, and factory.OpenWithOptions.

resume, err := gate.Pause(ctx)
// Check the errors, then copy the databases while writes are paused; reads continue.
resume()
```

`Pause` blocks new writes and waits for in-flight writes to finish. A write that waits longer than the gate's limit returns `*sqlstore.WriteGateError`, matching `sqlstore.ErrWriteGateTimeout` and `domain.ErrWritePaused`. Hosts can implement their own `sqlstore.WriteGate`; its `Enter` method receives the caller's context and defines its own bounded wait.

REST returns HTTP 503 with `Retry-After: 1` and `{"error":"write_paused"}` (`httpapi.ErrorCodeWritePaused`). MCP returns JSON-RPC error `mcp.CodeWritePaused` (-32053) with `data.reason = "write_paused"` and `Retry-After: 1`. Cancellation and deadlines still return 499 and 504. Without a gate, stores behave as before. See [ADR-0034](./.project/ADR-0034-sql-write-gate.md).

## Request body limits

| Configuration | Applies to | Default |
| --- | --- | --- |
| `httpapi.Config.MaxRequestBytes` | REST requests other than snapshot import, and the embedded `/mcp` handler | 1 MiB |
| `mcp.Config.MaxRequestBytes` | Standalone MCP handler, set with `mcp.WithConfig` | 1 MiB |
| `httpapi.Config.MaxSnapshotBytes` | `POST /api/v1/datasets/{dataset}/snapshot` (full and delta sync imports) | 256 MiB |

Zero selects the default. Negative values are rejected by `Config.Validate()`. `httpapi.NewHandler`, `mcp.NewHandler`, and `mount.Mount` return the handler and an error, and return no handler for invalid configuration. There is no unlimited setting. The standalone binary accepts `-max-request-bytes` and `-max-snapshot-bytes`.

An oversized REST body returns HTTP 413 with `{"error":"payload_too_large"}` (`httpapi.ErrorCodePayloadTooLarge`), detected through `*http.MaxBytesError`. An oversized MCP body returns HTTP 413 with JSON-RPC error `mcp.CodePayloadTooLarge` (-32013) and `data.reason = "payload_too_large"`.

A malformed REST body returns `domain.ErrValidation` and HTTP 400; a malformed MCP body returns JSON-RPC parse error -32700. The action endpoint `POST /api/v1/datasets/{dataset}/actions/{action}` is the only one that accepts a completely empty body. Each body must contain one JSON value; trailing whitespace is allowed, and any other trailing data is rejected. Unknown fields are still ignored at the transport decoding layer. See [ADR-0033](./.project/ADR-0033-request-body-limits.md).

### Request body read deadlines

The shared request body decoder sets a read deadline before reading the body and updates it as bytes arrive. It fails if no bytes arrive within the idle timeout, or if a complete fixed window receives fewer bytes than the configured minimum. The final partial window of a body that ends before the window expires does not need to meet the minimum. There is no fixed limit on the total duration of an upload that continues at an acceptable rate.

| Request | Idle timeout | Minimum throughput per fixed window |
| --- | --- | --- |
| REST other than snapshot import, and MCP | 10 seconds | 128 KiB per 20 seconds |
| Snapshot import (full and delta) | 30 seconds | 256 KiB per 40 seconds |

| `httpapi.Config` field | Standalone flag | Default |
| --- | --- | --- |
| `RequestBodyIdleTimeout` | `-request-body-idle-timeout` | 10s |
| `RequestBodyWindow` | `-request-body-window` | 20s |
| `RequestBodyMinBytes` | `-request-body-min-bytes` | 131072 |
| `SnapshotImportIdleTimeout` | `-snapshot-import-idle-timeout` | 30s |
| `SnapshotImportWindow` | `-snapshot-import-window` | 40s |
| `SnapshotImportMinBytes` | `-snapshot-import-min-bytes` | 262144 |

A standalone MCP handler accepts `RequestBodyIdleTimeout`, `RequestBodyWindow`, and `RequestBodyMinBytes` in `mcp.Config`. Embedded MCP uses the `httpapi.Config` normal request settings. Zero selects the default. Negative values are rejected by `Config.Validate()`, consistent with the request body size limits; these checks cannot be disabled.

The read deadline is cleared when the body has been read and before decoding returns, so processing the request or writing a long response is not limited by it. On a body timeout, the handler returns and an import slot is released by its existing deferred call. REST responds with HTTP 408 and `{"error":"request_body_timeout"}` (`httpapi.ErrorCodeRequestBodyTimeout`). MCP responds with HTTP 408 and JSON-RPC error `mcp.CodeRequestBodyTimeout` (-32048), with `data.reason = "request_body_timeout"`. The response sets `Connection: close`. If the client has already gone, the write fails and the connection closes. net/http cancels the request context when a read deadline expires; a body timeout is therefore classified as 408 before that cancellation is considered. If decoding stops before the end of the body for another reason, the connection is also closed so that the server does not drain the remaining body without a deadline.

This repository does not wrap ResponseWriters for logging or status capture. Host wrappers must implement `Unwrap() http.ResponseWriter` so that `http.ResponseController` can reach the underlying writer.

#### Unsupported read deadlines

Hosts can call `requestbody.CheckDeadlineSupport(w)` to verify deadline support through their middleware.

If `SetReadDeadline` returns `http.ErrNotSupported`, the decoder does not read the request body. It logs an error and returns HTTP 500 with `{"error":"body_deadline_unsupported"}` (`httpapi.ErrorCodeBodyDeadlineUnsupported`). MCP returns HTTP 500 with JSON-RPC internal error -32603 and `data.reason = "body_deadline_unsupported"`. An import slot is released by its existing deferred call. Hosts must add `Unwrap() http.ResponseWriter` to ResponseWriter middleware. `httptest.ResponseRecorder` does not support read deadlines; tests that call a handler directly can wrap it in a ResponseWriter that implements `SetReadDeadline(time.Time) error`, or use a real `httptest.Server`.

### Snapshot import concurrency

`httpapi.Config.MaxSnapshotImports` (standalone flag `-max-snapshot-imports`) limits concurrent full and delta snapshot imports per handler. Zero uses 1; negative values are rejected at construction. When all slots are occupied, another import is rejected immediately, before reading its body, with HTTP 503, `Retry-After: 1`, and `{"error":"snapshot_import_busy"}` (`httpapi.ErrorCodeSnapshotImportBusy`). The slot is released when the request finishes, including on errors, cancellation, and panics.

### Snapshot export wait

A full snapshot export waits for a free slot for up to `httpapi.Config.SnapshotExportWait` (standalone flag `-snapshot-export-wait`). Zero uses 5 seconds; negative values are rejected at construction. If the client cancels, the waiter returns 499; if the request deadline expires, it returns 504. If the maximum wait expires, it returns HTTP 503 with `Retry-After: 1` and `{"error":"snapshot_export_busy"}` (`httpapi.ErrorCodeSnapshotExportBusy`). A waiter that stops waiting does not retain or later take a slot. Delta exports do not wait.

### Deployment memory

Operators should set `GOMEMLIMIT` below the container memory limit, leaving headroom for memory not tracked by the Go runtime (for example, 80–90% of the container limit). Allow enough memory for the configured snapshot size and concurrency. The server does not set `GOMEMLIMIT` itself.

## Reusing body limits in host apps

Host applications can use `github.com/fastygo/server/pkg/requestbody` for JSON, multipart, and binary request bodies. The server's own REST and MCP handlers use the same package.

```go
func panel(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name string `json:"name"`
	}
	opts := requestbody.Options{MaxBytes: 64 << 10}
	if err := requestbody.DecodeJSON(w, r, opts, &input); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func upload(w http.ResponseWriter, r *http.Request) {
	body, err := requestbody.Reader(w, r, requestbody.Options{MaxBytes: 10 << 20})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	defer body.Close()
	r.Body = body

	if err := r.ParseMultipartForm(1 << 20); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	defer r.MultipartForm.RemoveAll()
	w.WriteHeader(http.StatusNoContent)
}
```

The example imports `github.com/fastygo/server/pkg/httpapi`, `github.com/fastygo/server/pkg/requestbody`, and `net/http`. For a binary upload, read directly from the reader returned by `requestbody.Reader`. Always close that reader; closing it clears the read deadline without draining unread data.

`requestbody.Options` sets `MaxBytes`, `IdleTimeout`, `Window`, and `MinBytes`. Zero fields use `requestbody.DefaultMaxBytes` (1 MiB), `requestbody.DefaultIdleTimeout` (10 seconds), `requestbody.DefaultWindow` (20 seconds), and `requestbody.DefaultMinBytes` (128 KiB). Negative values are rejected by `Options.Validate()` and when reading starts. `AllowEmpty` permits an empty JSON body, and `Logger` selects the logger for configuration errors.

`httpapi.WriteError` and `httpapi.ClassifyError` map oversized bodies to 413, body timeouts to 408, and malformed JSON to 400. If the ResponseWriter does not support read deadlines, no body is read and the error maps to HTTP 500 `body_deadline_unsupported`. Every ResponseWriter wrapper must implement `Unwrap() http.ResponseWriter`. A host test can send a request through its middleware chain to a handler that calls `requestbody.CheckDeadlineSupport(w)` and fail if the result matches `errors.Is(err, http.ErrNotSupported)`.

## Architecture decisions

See the [ADR index](./.project/README.md) for every architecture decision record with a one-line summary, and the [SLOs](./.project/SLO.md) for service objectives.

## API compatibility

CI compares the exported API of all public packages in the root module with `apidiff`. Internal packages are excluded, and `main` packages export nothing to importers.

The baseline is the highest semantic version among `v0.*` tags reachable from the checked-out commit. If there is no such tag, CI uses the commit SHA in [`.project/api-baseline`](./.project/api-baseline).

To run the check locally:

```sh
go install golang.org/x/exp/cmd/apidiff@v0.0.0-20261221221335-b60be12c2001
python3 scripts/check-api.py
```

Compatible additions pass. An incompatible change fails CI unless it is documented in one of these ways, together with the breaking change:

1. Add a new `.project/ADR-NNNN-*.md` (and list it in the [ADR index](./.project/README.md)) or update an existing ADR to explain the change and the migration.
2. Add each incompatible change reported by `apidiff` as an exact line to [`.project/api-breaking-changes.allow`](./.project/api-breaking-changes.allow). Every reported change must be listed.

The check considers ADR changes and new allow-list entries accumulated since the baseline, so an approved change continues to pass in later commits. After an approved breaking change, optionally reset the baseline: run `git rev-parse HEAD > .project/api-baseline` in a follow-up commit and remove the old entries from the allow list. Do this only after the approved change is on `main`. Once `v0.*` tags exist, the latest tag replaces this file automatically.

## Verification and security

Short fuzzing runs for 15 seconds per target on every push and pull request; a nightly workflow runs each target for three minutes and uploads failing inputs. Run `python3 scripts/fuzz.py 15s` locally. Commit any minimized failing input under `testdata/fuzz` together with the fix.

CI and the nightly workflow run `go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...`. Fix reachable vulnerabilities by updating dependencies or the Go toolchain.

`python3 scripts/check-docs.py`, also part of the push gate, checks that the [ADR index](./.project/README.md) matches the ADR files and that local links in Markdown files point to existing files.

## Verification

```bash
bash scripts/push-gate.sh
```

To run the live contract test suite against PostgreSQL:

```bash
FASTYGO_TEST_ALLOW_TRUNCATE=1 FASTYGO_TEST_POSTGRES_DSN="postgres://..." go test -race ./pkg/store/postgres
```

## Quickstart

```bash
go run ./cmd/fastygo-server --listen 127.0.0.1:8080 --dsn sqlite://./fastygo.db --offline
```

Online mode denies access unless credentials carry dataset grants:

```bash
go run ./cmd/fastygo-server --offline=false --credentials ./credentials.json
```

`credentials.json` is an array of `{"token", "id", "grants": [{"dataset", "role": "read|write|admin", "pii"}]}`.
Alternatively set `FASTYGO_SERVER_BEARER_TOKEN` and `FASTYGO_SERVER_BEARER_GRANTS` (a JSON grants array).

### Custom authentication

Embedded hosts can replace the default static-token authentication for REST and `/mcp`:

```go
a := httpapi.AuthenticatorFunc(func(r *http.Request) (domain.Principal, error) {
    // Validate the request and return a principal, optionally wrapped with domain.WithTenant.
    return nil, domain.ErrUnauthenticated
})
h, err := httpapi.NewHandler(svc, cfg, httpapi.WithAuthenticator(a))
if err != nil {
    return err
}
// mount.Mount(mux, svc, cfg, httpapi.WithAuthenticator(a)) accepts the same option.
standaloneMCP, err := mcp.NewHandler(svc, httpapi.PrincipalFunc(a))
if err != nil {
    return err
}
```

Without this option, `httpapi.StaticTokens(cfg)` provides the existing static bearer-token behavior, including the standalone binary. No credentials (`domain.ErrUnauthenticated`) and invalid credentials (`domain.ErrInvalidCredentials`) return 401; an authenticated but forbidden caller (`domain.ErrForbidden`) returns 403. Authentication error responses do not reveal which check failed. The `fastygo/auth` `TokenGuard` implements `httpapi.Authenticator`; the server does not depend on `fastygo/auth` or `go.laravel.com`. See [ADR-0026](./.project/ADR-0026-authentication-port.md).

### Entity v3 PIM keys

Entity v3 documents may declare field `uniqueWith` and collection `attributeSets`, `attributeSetField`, `attributesField` and `variantAxes`. `uniqueWith: ["tenant_id"]` makes a field unique within each tenant. The server enforces that key with a unique logical index named as the upstream DDL index. Attribute values in `attributesField` are validated on create and patch, including MCP. `variantAxes` is read-only metadata on the collection. Schemas that omit these keys keep their stored fingerprint and indexes. See [ADR-0024](./.project/ADR-0024-entity-v3-pim-keys.md).

Unique indexes, including `uniqueWith` and explicitly declared unique indexes, treat an empty string as a value: two records with the same key return `domain.ErrDuplicate`. Only null or missing key parts skip uniqueness. This is a breaking change for previously declared unique indexes, which skipped empty strings. Existing SQL indexes are backfilled on startup; startup fails if legacy data already contains duplicates under the new rule. See [ADR-0024](./.project/ADR-0024-entity-v3-pim-keys.md).

## List filters and streaming export

`records.list` still accepts equality filters as `{"field","value"}`. The same `filters` array may also contain `{"op":"contains","field","value"}` (case-insensitive substring; Unicode lowercasing, without folding U+0451 to U+0435), `{"op":"in","field","values"}`, `{"op":"hasAny","field","values"}` for JSON-array tags, and `{"op":"range","field","from","to"}` (inclusive `from`, exclusive `to`; either bound optional). `{"op":"eq","field","value"}` is accepted as equality. Memory, SQLite, PostgreSQL evaluate these predicates before cursor pagination and keep tenant scope and strict mode. A filter on a PII field, including `contains`, requires `pii.read`, the same capability required to read that field. `(*service.CoreService).StreamRecords` walks matching records in cursor batches of at most 100 and applies the same filters, tenant scope and PII masking as list. See [ADR-0025](./.project/ADR-0025-list-filters-and-streaming-export.md).

## Aggregation and Top-N queries

`ports.RecordAggregator` and `(*service.CoreService).Aggregate` run SQL-pushed aggregations (`count`, `sum`, `avg`, `min`, `max`) with optional `GroupBy`, `OrderBy`, group `Limit`, and an arbitrary boolean `Where` predicate tree (`and`, `or`, `not`, `eq`, `ne`, `lt`, `lte`, `gt`, `gte`, `in`, `isNull`, `contains`, `hasAny`, `range`). `ListRecordsQuery` accepts the same boolean `domain.Filter` trees in `Predicates` plus multi-field `OrderBy` (with `NULLS LAST` and stable tie-break by public record ID) and `Offset`/`Limit` pushed to SQL without loading full collections into memory.

- Tenant scope and strict mode apply before filtering, grouping, and sorting.
- Entity v3 field existence and type rules are validated (`domain.ErrValidation`), and referencing any PII field requires `pii.read` (`domain.ErrForbidden`).
- Aggregation is available only through the Go API. There is no built-in REST aggregation endpoint or MCP aggregation tool.
- Semantics are identical across Memory, SQLite, and PostgreSQL. See [ADR-0029](./.project/ADR-0029-sql-aggregation-and-top-n-queries.md).

### Time buckets on system timestamps

`AggregateSpec.Groups []domain.AggregateGroup` adds grouping keys after `GroupBy`. `AggregateGroup{Field, Bucket, Alias}` may reference the system columns `$createdAt` and `$updatedAt` (`domain.SystemFieldCreatedAt`, `domain.SystemFieldUpdatedAt`) with `Bucket` `day`, `week` (ISO week, Monday start), or `month`, all in UTC. Bucket values are canonical RFC3339 UTC bucket starts such as `2026-12-28T00:00:00Z` on every driver. `$createdAt` and `$updatedAt` are also accepted in `GroupBy`, `Where`/`Predicates` (`eq`, `ne`, `lt`, `lte`, `gt`, `gte`, `in`, `range`, `isNull`; RFC3339 bounds), and Top-N `ListQuery.OrderBy`. Aggregate `OrderBy` refers to group keys or metric aliases.

Without an `Alias`, a group's result key is its field name unchanged, so grouping by `$createdAt` returns `$createdAt`, distinct from a data field named `createdAt`. Set `Alias` to choose another key.

Bare `createdAt` and `updatedAt` are ordinary data fields: they must be declared by the collection, otherwise the query returns `domain.ErrValidation`. Buckets on them are rejected. Plain equality `ListQuery.Filters` always address data fields.

**Breaking change:** commit d54153f treated bare `createdAt`/`updatedAt` as system columns. Use the `$`-prefixed names to query system timestamps.

```go
spec := domain.AggregateSpec{
    Where:   &policy,
    Groups:  []domain.AggregateGroup{{Field: domain.SystemFieldCreatedAt, Bucket: domain.BucketDay, Alias: "day"}},
    Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
    OrderBy: []domain.AggregateSort{{Field: "day"}},
}
```

See [ADR-0030](./.project/ADR-0030-time-bucket-grouping-system-timestamps.md).

## Nesting limits

- `domain.MaxFilterDepth` is 32 for `and`, `or`, and `not` filter trees, including `AggregateSpec.Where`. The root filter has depth 0. The limit applies to decoding, encoding, validation, SQL compilation, and in-memory matching.
- `domain.MaxNestingDepth` is 10,000 nested arrays and objects for portable JSON, record data, snapshots, intake payloads, MCP JSON-RPC parameters, and redacted module results. Pagination cursors are opaque identifiers encoded with base64 and are not parsed as nested data.

Requests that exceed these limits return `domain.ErrValidation`. See [ADR-0025](./.project/ADR-0025-list-filters-and-streaming-export.md).

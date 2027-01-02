# ADR-0035: MCP Parity with the REST API

- **Status:** Accepted
- **Date:** 2027-01-02
- **Repository:** `fastygo/server`

## Context

REST, MCP, and the admin UI call the same `service.CoreService`, so authorization, schema validation, record versions, tombstones, and tenant scoping already behave the same on every transport. The set of operations did not. Before this change the built-in MCP tools were `datasets.list`, `records.list`, `records.query`, and `records.create`, plus module tools. An agent could create and read records but could not open, update, or delete one record, change a schema, manage indexes, exchange snapshots, inspect sync conflicts or dead jobs, submit intake, run an arbitrary module action, or read capabilities and the OpenAPI document. `datasets.create` was also missing from MCP, although it had been assumed to exist.

## Decision

- MCP gains one built-in tool for every REST operation that had no MCP counterpart. Each tool calls the same `CoreService` method as its REST route with the principal resolved by the MCP transport, so capability checks, dataset grants, PII redaction, and tenant scoping are identical.

| REST route (relative to the base path) | MCP tool |
| --- | --- |
| `GET /capabilities` | `capabilities` |
| `GET /openapi.yaml` | `openapi.get` |
| `GET /datasets` | `datasets.list` |
| `POST /datasets` | `datasets.create` |
| `PUT /datasets/{dataset}/schema` | `datasets.set_schema` |
| `GET /datasets/{dataset}/collections/{collection}/records` | `records.list` |
| `POST /datasets/{dataset}/collections/{collection}/records` | `records.create` |
| `GET /datasets/{dataset}/collections/{collection}/records/{id}` | `records.get` |
| `PATCH /datasets/{dataset}/collections/{collection}/records/{id}` | `records.patch` |
| `DELETE /datasets/{dataset}/collections/{collection}/records/{id}` | `records.delete` |
| `POST /datasets/{dataset}/indexes` | `indexes.ensure` |
| `GET /datasets/{dataset}/jobs/dead` | `jobs.dead` |
| `POST /datasets/{dataset}/jobs/dead/{id}/retry` | `jobs.retry` |
| `POST /datasets/{dataset}/actions/{action}` | `actions.execute` |
| `POST /datasets/{dataset}/mutations/{binding}` | `intake.submit` |
| `GET /datasets/{dataset}/snapshot` | `snapshots.export` |
| `POST /datasets/{dataset}/snapshot` | `snapshots.apply` |
| `GET /datasets/{dataset}/conflicts` | `sync.conflicts` |
| `DELETE /datasets/{dataset}/conflicts/{collection}/{id}` | `sync.resolve` |

- Path parameters become tool arguments with the same names in camel case (`datasetId`, `collection`, `id`, `binding`, `action`). `datasets.set_schema` takes the Entity v3 model in `schema`, and `snapshots.apply` takes the snapshot object in `snapshot`. `records.patch` requires `version` for optimistic concurrency, and a stale version returns the existing `-32000` error with the version conflict message, matching REST 409.
- Every tool has a JSON input schema in `tools/list`. Results use the same JSON shapes as the REST responses. `openapi.get` returns the YAML document in `{"openapi": "..."}`.
- Tool errors keep the existing MCP mapping: service errors use `-32000`, malformed arguments use `-32602`, `write_paused` uses `-32053` with `data.reason`, and cancellation and deadlines keep the ADR-0031 mapping.
- `snapshots.apply` takes an import slot before reading its arguments and releases it afterwards, like REST. `snapshots.export` with `since` equal to 0 waits for an export slot up to `SnapshotExportWait`; delta exports do not wait. The embedded MCP handler shares the slot channels of the REST handler, so REST and MCP imports and exports compete for the same limits. When no slot is available the tool returns `-32000` with `data.reason` set to `snapshot_import_busy` or `snapshot_export_busy` and `Retry-After: 1`, the JSON-RPC equivalent of the REST 503 responses.
- Size limit: every MCP request, including `snapshots.apply`, is bounded by the MCP request body limit `MaxRequestBytes` (default 1 MiB), which is smaller than the REST snapshot import limit `MaxSnapshotBytes` (default 256 MiB). `snapshots.apply` also rejects a `snapshot` value larger than `MaxSnapshotBytes` with `-32013` and `data.reason = "payload_too_large"`. Snapshots larger than the MCP request body limit must be imported through REST. Raising `MaxRequestBytes` raises this ceiling for all MCP requests.
- A standalone `mcp.Handler` applies the same default snapshot limits with its own slots. `mcp.WithSnapshotLimits` changes them, and `mcp.WithSnapshotSlots` shares slots. `mcp.WithBasePath` sets the base path reported by `capabilities` and used by `openapi.get`; the embedded handler receives the REST base path.
- `capabilities` mirrors the unauthenticated REST endpoint and returns only server metadata and registered module names.
- `TestEveryRESTRouteHasMCPTool` parses the route registrations in the `httpapi` package source with `go/ast`, maps each route to an MCP tool, checks that the tool is listed by `tools/list`, and fails with the missing routes. `GET /healthz`, `GET /readyz`, and `POST /mcp` are exempt. A registration that is not a literal or a base-path concatenation fails the test, so new routes cannot slip past it unnoticed.

## Consequences

- Agents can perform every REST operation through MCP with the same permissions and results.
- Provider and module tools cannot reuse the new built-in names; construction fails with `domain.ErrDuplicate`, as for the existing built-in tools.
- The default MCP agent principal has no `schema.write`, `snapshot.read`, or `snapshot.write` capability, so schema, index, snapshot, conflict, and dead-job tools require a credential with `mcpFullAccess` or a custom authenticator, just as the corresponding REST routes require admin grants.
- The exported additions are compatible: `mcp.SnapshotLimits`, `mcp.SnapshotSlots`, `mcp.NewSnapshotSlots`, `mcp.ShareSnapshotSlots`, `mcp.WithSnapshotLimits`, `mcp.WithSnapshotSlots`, `mcp.WithBasePath`, `mcp.DefaultMaxSnapshotBytes`, `mcp.DefaultSnapshotExportWait`, and the reason constants.

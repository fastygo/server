# ADR-0033: Request Body Limits

- **Status:** Accepted
- **Date:** 2027-01-02
- **Repository:** `fastygo/server`

## Context

One process serves an entire installation. Previously the REST and MCP handlers decoded request bodies without a size limit, so a single large request could exhaust memory and stop the installation. The module action endpoint also ignored decoding errors and executed the action anyway.

## Decision

### Limits

| Configuration | Endpoints | Default |
| --- | --- | --- |
| `httpapi.Config.MaxRequestBytes`, `mcp.Config.MaxRequestBytes` | All REST request bodies except snapshot import, and MCP `POST /mcp` | 1 MiB (1,048,576 bytes) |
| `httpapi.Config.MaxSnapshotBytes` | `POST {basePath}/datasets/{dataset}/snapshot`, used for full and delta sync imports | 256 MiB (268,435,456 bytes) |

A zero value selects the default. Negative values are rejected, and the limits cannot be disabled. Construction now fails with an error; see the follow-up below. The standalone binary accepts `-max-request-bytes` and `-max-snapshot-bytes` and exits before starting if either is negative.

The MCP handler embedded in `httpapi` uses the REST handler's `MaxRequestBytes`. A standalone MCP handler is configured with `mcp.WithConfig`.

The audit found eight REST body reads and one MCP body read. Snapshot import is the only large-upload endpoint. Module actions, mutation intake, and MCP tools each submit a single action or record and use the default limit. Blob storage and blob streaming are service and storage interfaces with no HTTP upload endpoint; they remain unchanged and streaming.

All nine reads use one shared decoder, which wraps the body in `http.MaxBytesReader`. The decoder stops at the limit regardless of `Content-Length`. A repository test fails if production code reads a request body outside this decoder.

### Errors

- REST: an oversized body returns HTTP 413 with `{"error":"payload_too_large"}`. The value is `httpapi.ErrorCodePayloadTooLarge`. `httpapi.ClassifyError` detects `*http.MaxBytesError`, including wrapped errors.
- MCP: an oversized body returns HTTP 413 with JSON-RPC error `mcp.CodePayloadTooLarge` (-32013), message `payload_too_large`, and `data.reason = "payload_too_large"`. This code is in the JSON-RPC server error range -32000 to -32099. Previously used codes in that range are -32000, -32001, -32003, -32008, and -32054.
- REST: a malformed, empty, wrongly typed, or otherwise undecodable required body returns `domain.ErrValidation` and HTTP 400.
- MCP: a malformed body also produces `domain.ErrValidation` in the shared decoder. On the wire, MCP keeps its JSON-RPC parse error -32700, and nesting-depth errors keep -32602.
- `POST {basePath}/datasets/{dataset}/actions/{action}` still accepts a completely empty body, detected as `io.EOF` with no bytes read, and calls the action with nil input. Any other invalid body is rejected before the action runs.
- MCP module tools reject malformed `arguments` with -32602 instead of ignoring them. Omitted arguments remain allowed.

### JSON format

Each request contains exactly one JSON value. Trailing JSON whitespace (space, tab, carriage return, line feed) is allowed and counts toward the size limit. Any other trailing data, including a second JSON value, is rejected.

The decoder does not enable `DisallowUnknownFields`, because none of these transport endpoints previously rejected unknown fields. Unknown fields keep their previous behavior.

## Consequences

**Client-visible breaking changes:** request bodies are no longer unlimited. Clients sending more than 1 MiB to an ordinary endpoint must reduce the request or the operator must raise the limit. Clients importing a snapshot larger than 256 MiB need a higher `MaxSnapshotBytes`, delta snapshots, or a direct service call. Module actions no longer execute when their body is malformed. Requests containing trailing data after the first JSON value are rejected. MCP module tools reject malformed arguments. The exported Go API changes are additive.

Limits apply per request. Concurrent requests can each use memory up to their limit, and decoded JSON uses more memory than its encoded size. Operators should choose limits according to available memory.

## Follow-up: fail-fast construction, concurrent imports, and deployment memory

### Construction

`httpapi.Config.Validate()` and `mcp.Config.Validate()` validate configured limits and return an error wrapping `domain.ErrValidation`. `MaxRequestBytes`, `MaxSnapshotBytes`, and `MaxSnapshotImports` reject negative values. A negative `MaxSnapshotExports` still disables the export limit, as before.

**Breaking Go API change:**

```text
httpapi.NewHandler(svc, cfg, opts...) (*httpapi.Handler, error)
mcp.NewHandler(svc, principalFn, opts...) (*mcp.Handler, error)
mount.Mount(mux, svc, cfg, opts...) (*httpapi.Handler, error)
```

These constructors return an error and no handler when construction fails, replacing the previous behavior of answering each request with HTTP 500. `mount.Mount` registers nothing on error. MCP handler construction errors, including tool collisions, are also returned directly. `httpapi.NewHandler` propagates an error from its embedded MCP handler.

The existing constructors were changed instead of adding a parallel `NewHandlerE` or `New` API. The API is not frozen and there are no tags, so a single constructor for each transport avoids keeping two construction paths, one of which would still need to panic or defer errors. Migration: change `h := httpapi.NewHandler(...)` to `h, err := httpapi.NewHandler(...); if err != nil { return err }`, and do the same for MCP and `mount.Mount`. External callers of `mcp.NewHandler`, such as the test in `fastygo/crm`, must be updated.

`mcp.NewHandlerWithTools` remains as a deprecated alias of `mcp.NewHandler`. `mcp.Handler.Err` remains for compatibility and returns nil for a successfully constructed handler.

The standalone binary validates its limit flags before opening the store and exits with status 2, writing the reason to stderr.

### Snapshot import concurrency

`httpapi.Config.MaxSnapshotImports` limits concurrent imports through `POST {basePath}/datasets/{dataset}/snapshot`, for both full and delta snapshots. Zero uses 1; negative values are rejected so that imports always remain bounded. The standalone binary accepts `-max-snapshot-imports`.

The limit is per handler instance and uses a separate semaphore from snapshot exports. When all slots are occupied, the handler rejects the request immediately, before reading its body, with HTTP 503, `Retry-After: 1`, and `{"error":"snapshot_import_busy"}` (`httpapi.ErrorCodeSnapshotImportBusy`). Saturated exports previously queued requests and had no rejection response, so imports define this new response.

The slot is released with `defer` when the handler returns, including after completion, decoding or validation errors, cancellation, and panics.

### Deployment memory

Operators should set the `GOMEMLIMIT` environment variable below the container memory limit, leaving headroom for memory that the Go runtime does not track, for example about 80–90% of the container limit. Account for `MaxSnapshotBytes` multiplied by `MaxSnapshotImports`, because decoded snapshots use more memory than their encoded size. The server does not set `GOMEMLIMIT` itself.

## Follow-up: bounded snapshot export wait and client disconnects

- A full snapshot export waits for a slot by selecting on the export semaphore, the request context, and a timer. If the client disconnects or cancels, the waiter returns 499 according to `httpapi.ClassifyError` (ADR-0031). If the request deadline expires, it returns 504 with `{"error":"gateway_timeout"}`.
- `httpapi.Config.SnapshotExportWait` (standalone flag `-snapshot-export-wait`) limits this wait. Zero uses the default of 5 seconds; negative values are rejected at construction. When the wait expires, the response is HTTP 503 with `Retry-After: 1` and `{"error":"snapshot_export_busy"}` (`httpapi.ErrorCodeSnapshotExportBusy`), consistent with rejected imports.
- Exports keep a bounded queue instead of rejecting immediately like imports, preserving their existing queuing behavior for short bursts while preventing an unlimited wait. Delta exports still do not use export slots.
- Waiting starts no goroutine, and the timer is stopped when the waiter returns. If a canceled waiter acquires a slot at the same moment its context ends, it releases that slot immediately. A waiter that has returned cannot take a slot later.
- Import slots are released by deferred calls when the import handler returns. When a client disconnects during an upload, the blocked body read fails and the handler returns. A deterministic test over a real HTTP connection verifies this for both Content-Length and chunked requests.

**Client-visible breaking change:** a queued full snapshot export now fails after 5 seconds by default instead of waiting indefinitely. Operators can increase `SnapshotExportWait`.

## Follow-up: progress-based request body read deadlines

The standalone server previously set only `ReadHeaderTimeout`. A client could send a snapshot import slowly and hold the single import slot indefinitely. A server-wide `ReadTimeout` would reject legitimate large imports, so the shared decoder uses `http.NewResponseController(w).SetReadDeadline` instead. Fixed throughput windows are slightly longer than the corresponding idle timeouts, so both an idle stall and a continuous trickle are detected by their respective checks.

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

**Client-visible breaking change:** request bodies that stall or arrive below the minimum throughput now fail with HTTP 408. Operators can increase the configured timeouts or lower the minimum byte counts.

No incompatible exported Go API change is introduced: the new configuration fields and constants are additions.

## Follow-up: public request body API

The shared decoder is promoted from `internal/requestbody` to `pkg/requestbody`. A separate package keeps `pkg/httpapi` focused and allows both REST and MCP to use the same public functions; `pkg/httpapi` imports `pkg/mcp`, so MCP cannot use wrappers in `pkg/httpapi`. The public API consists of `Options` and its `Validate` method, four default constants, `DecodeJSON`, `Reader`, and `CheckDeadlineSupport`. `DecodeJSON` and raw or multipart uploads share one bounded reader. Errors use the existing `httpapi.WriteError` and `httpapi.ClassifyError` mapping. Generic configuration helpers moved to `internal/limits`. Snapshot imports explicitly pass their larger limits and longer timeouts through the same API.

The new package is an additive exported API change. `requestbody.CheckDeadlineSupport` checks a ResponseWriter and its `Unwrap` chain without changing the connection deadline. There is no fallback when read deadlines are unsupported: decoding and raw reading fail with HTTP 500 `body_deadline_unsupported` before reading the body.

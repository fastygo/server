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

A zero value selects the default. Negative values are rejected, and the limits cannot be disabled. An HTTP handler with a negative limit answers every request with HTTP 500. A standalone MCP handler reports the error through `Handler.Err` and `NewHandlerWithTools`, and answers with a JSON-RPC internal error. The standalone binary accepts `-max-request-bytes` and `-max-snapshot-bytes` and exits before starting if either is negative.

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

# ADR-0031: Request Cancellation and Timeouts

- **Status:** Accepted
- **Date:** 2027-01-01
- **Repository:** `fastygo/server`

## Context

When a browser navigates away, it aborts in-flight requests. REST previously reported the resulting context cancellation as HTTP 500. Deadlines also had no distinct response.

## Decision

- `httpapi.ClassifyError` classifies REST errors, and MCP uses the same internal classifier.
- A canceled request context takes precedence for every error response and records HTTP 499 (`httpapi.StatusClientClosedRequest`). No body is written to the disconnected client.
- Otherwise, existing domain errors retain their statuses. An error wrapping `context.Canceled` returns 499. REST never writes a body for 499. If an internal MCP operation is canceled while the client remains connected, MCP writes JSON-RPC -32008 with `data.reason = "request_canceled"`.
- An error wrapping `context.DeadlineExceeded`, or an otherwise unknown error on an expired request, returns 504. The REST body is `{"error":"gateway_timeout"}`. MCP returns JSON-RPC -32054 with `data.reason = "gateway_timeout"`.
- Protected REST requests and MCP requests whose context has already ended are rejected before execution.
- An authenticator that returns a context error still fails closed; the response contains no authenticator details.
- A queued full snapshot export whose request ends uses the same mapping instead of the previous 503 response (ADR-0022).
- Cancellations are logged at debug level and deadlines at info level. Unknown internal errors are now logged at error level. Other internal errors keep their responses: REST 500, and MCP HTTP 200 with JSON-RPC -32000.
- SQL storage (SQLite, PostgreSQL, MariaDB) preserves database/sql context errors and wraps additional context with `%w`. If a public SQL store operation fails after its context ended and the error does not already identify the context, the store wraps both the context error and the original error. This covers driver interruption errors and `sql.ErrTxDone`. Successful operations remain successful. Memory operations that support cancellation return the context error directly.

## Consequences

- Hosts and monitoring can distinguish client disconnects from server failures.
- Embedded hosts may observe new log entries for internal errors and can redirect them with `httpapi.WithLogger` or `mcp.WithLogger`.

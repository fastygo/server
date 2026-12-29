# ADR-0011: API and Entity v3 Contract Tests

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Wire formats and the Entity v3 fingerprint could change without notice.

## Decision

- `pkg/contract` pins the Entity v3 fingerprint, the generated OpenAPI document, MCP tool definitions, and REST and MCP response shapes in golden files.
- OpenAPI now lists write operations, intake bindings, and module actions. MCP tools declare an `inputSchema`.
- The Entity v3 projection accepts reference enum `options` and the `decimal`, `money`, `belongsTo`, and `manyToMany` types.
- Intentional changes are recorded with `go test ./pkg/contract -update`.

## Consequences

- The projection is not fully conformant with `smarty-cab/entity`: `$schema` is required here, and the fingerprint differs from the reference canonical form.

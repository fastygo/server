# ADR-0003: Unified API, MCP Surface & Capability Governance

- **Status:** Accepted
- **Date:** 2026-12-28
- **Repository:** `fastygo/server`

## Context

Both human-facing clients (SSR starters, SPAs, native desktop apps) and AI agents (via MCP) need reliable, consistent access to the same server core without diverging business rules or leaking PII.

## Decision

### 1. Single Service Core Behind HTTP REST & MCP

- All mutations and queries execute through `CoreService`.
- **HTTP REST surface** uses a configurable base path (default `/api/v1`, optional `/v1` alias) with generic schema-driven endpoints:
  - `GET /healthz`, `GET /readyz`, `GET /api/v1/capabilities`
  - `GET/POST/PUT/DELETE /api/v1/datasets/{dataset}/schema`
  - `GET/POST /api/v1/datasets/{dataset}/collections/{collection}/records`
  - `GET/PATCH/DELETE /api/v1/datasets/{dataset}/collections/{collection}/records/{id}`
  - `POST /api/v1/datasets/{dataset}/actions/{module}.{action}` (non-CRUD domain actions registered by `ports.Module`, e.g. `cms.publish`, `crm.stage.transition`)
  - `POST /api/v1/datasets/{dataset}/mutations/{binding}` (idempotent public/signed `MutationBinding` / `IntakeEnvelope` intake)
  - `GET/POST /api/v1/datasets/{dataset}/snapshot` (export/import & delta sync with `tombstones`)
  - `GET /api/v1/openapi.yaml` (generated dynamically from the active Entity v3 schema and registered modules, never hand-edited static YAML)
- **MCP surface** (`POST /mcp`, JSON-RPC 2.0: `initialize`, `tools/list`, `tools/call`) exposes core CRUD, snapshot, and every `ports.Module` custom tool through the same capability checks.

### 2. `Capability` + `Principal` Authorization Model

- Every service method declares the exact `Capability` it requires (e.g. `schema.read`, `records.read`, `records.write`, `snapshot.export`, `pii.read`).
- **Offline / Local Mode:** `OfflinePrincipal` grants all local capabilities with zero login friction.
- **Online / Shared Mode:** `TokenPrincipal` resolves capabilities from bearer tokens, API keys, or host starter sessions.
- **PII-Safe MCP Defaults:** collections or fields marked as PII are NEVER included in default agent scopes; reading or mutating them requires explicit opt-in capability grants. Password hashes and raw secrets are never serialized in any response or log.

## Consequences

- Adding a domain pack (`cms`, `crm`) automatically gains REST, dynamic OpenAPI, MCP tools, and capability enforcement without duplicating transport code.

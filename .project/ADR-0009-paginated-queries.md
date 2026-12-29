# ADR-0009: Paginated and Filtered Queries

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

Listing records always materialized the whole collection.

## Decision

- `ports.QueryStore` runs keyset-paginated queries ordered by record ID, with equality filters and a page limit (default 100, max 1000).
- SQL drivers push filters into SQL. A declared single-field index (`domain.FieldIndex`) is used when present; otherwise the JSON value is compared in the database.
- REST exposes `?limit=`, `?cursor=`, and `?filter.<field>=` on the records list, and `POST /datasets/{dataset}/indexes`. MCP exposes `records.query`.

## Consequences

- A records list request without query parameters keeps returning every record for compatibility.
- Filters on PII fields require `pii.read`.

# ADR-0025: List Filters and Streaming Export

- **Status:** Accepted
- **Date:** 2026-12-31
- **Repository:** `fastygo/server`

## Context

The consumer `fastygo/core` applies substring search, tag filters and calendar ranges in process, and exports records by reading them all. The store listed records with equality filters only (`domain.Eq`). Those features need predicates that run in the store, stay stable under cursor pagination, and keep tenant scope, strict tenant mode and PII rules.

## Decision

- `domain.ListQuery.Filters` remains `[]Eq` with the historical JSON shape `{"field","value"}`. New operators are stored in `ListQuery.Predicates`, which is not decoded by the default JSON unmarshaler. `domain.DecodeListQuery` reads a mixed `filters` array. A missing or empty `op` is equality. `ListQuery.MarshalJSON` writes equality filters without `op` and writes other predicates with `op`.
- Operators:
  - `{"op":"contains","field":...,"value":...}`: case-insensitive substring of a string field. Matching uses Unicode lowercasing (`strings.ToLower`). It does not fold U+0451 to U+0435. `%`, `_` and `!` are literal characters. Non-string values do not match.
  - `{"op":"in","field":...,"values":[...]}`: the field equals any listed value, using the same scalar encoding as equality indexes. An empty listed value does not match, matching equality filters.
  - `{"op":"hasAny","field":...,"values":[...]}`: a JSON array field contains any listed scalar value. A missing field, or a field that is not an array, does not match.
  - `{"op":"range","field":...,"from":...,"to":...}`: inclusive `from`, exclusive `to`. Either bound may be omitted, but not both. JSON numbers are accepted and stored as decimal strings. A numeric field is compared numerically when every present bound parses as a number. A string field, including ISO-8601 date, datetime and timestamp strings, is compared lexicographically. A non-numeric bound does not match a numeric field. Other JSON types do not match.
- Unknown operators, an empty predicate field, empty `in` or `hasAny` values, and a range with neither bound return `domain.ErrValidation`.
- Memory, SQLite, PostgreSQL apply the predicates before cursor pagination, in record ID order. Equality-only lists keep the previous execution path. SQL predicates are parameterized. Field names are interpolated only after they match `^[A-Za-z][A-Za-z0-9_-]{0,63}$`, and the service also requires every filter field to exist in the collection schema.
- SQLite `lower()` and `LIKE` fold ASCII only, so contains uses the deterministic scalar function `fastygo_lower`, registered by the SQLite driver and implemented with `strings.ToLower`. PostgreSQL uses `LOWER`. LIKE uses `ESCAPE '!'`.
- Tenant scope is applied with the predicates, before pagination. A strict scope that does not configure the collection returns `domain.ErrTenantUnconfigured`.
- PII: a filter on a PII field, including `contains`, requires the same capability as reading that field, `pii.read`, unless the call is inside an internal module action. Without it the list is rejected with `domain.ErrForbidden`. A collection marked PII is not readable without `pii.read`, so it cannot be filtered either. Returned records are redacted with the same rules as `ListRecordsQuery`.
- MCP `records.list` accepts the operator objects in `filters`. The historical equality object still works. `DecodeListQuery` is used instead of an unmarshaler on `ListQuery`, because embedding `ListQuery` in the tool arguments would otherwise consume sibling fields such as `datasetId`.
- `ports.RecordStreamer` is implemented by `(*service.CoreService).StreamRecords`. It walks `ListRecordsQuery` in cursor pages of at most `service.StreamBatchSize` (100) records and calls the callback for each record. A positive query limit caps how many records are delivered. A callback error stops the stream. Tenant scope, filters and PII masking are those of `ListRecordsQuery`.
- A store that does not implement `ports.RecordLister` still serves equality lists through page queries. If such a store is asked for predicates, the service returns `domain.ErrValidation` instead of ignoring them.

## Consequences

- Consumers can push substring, membership, tag and range filters into the store and export matches without loading the whole result.
- The range upper bound is exclusive. `fastygo/core` currently treats its range upper bound as inclusive, so a caller that wants the core behavior must pass the next bound.
- Contains does not normalize U+0451 and U+0435.
- Predicate filters scan JSON unless a later index is added. They are correct but not index-accelerated.

## Addendum (2027-01-02): Nesting limits

- Filter decoding, encoding, schema validation, SQL compilation, and memory matching enforce the existing limit of 32 (`domain.MaxFilterDepth`, root at depth 0), also for `AggregateSpec.Where`.
- Portable JSON, JSON sub-schema validation, default-value copying, enum comparison, canonical encoding, record and snapshot writes, intake, sync merges, MCP JSON-RPC parameters, and redaction of module results reject more than 10,000 nested arrays or objects (`domain.MaxNestingDepth`), including cyclic values.
- Operations that return errors report `domain.ErrValidation`. `Filter.Matches` returns false and `Filter.Fields` returns no fields for a tree that exceeds the limit. `Record.ContentHash` uses a bounded fallback. Pagination cursors decode a base64 identifier without recursive parsing.

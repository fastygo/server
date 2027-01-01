# ADR-0029: SQL-Pushed Aggregation and Top-N Queries

## Status

Accepted

## Context

Consumers such as `fastygo/core` build dashboard metrics and table widgets over tenant-scoped collections with record-level access policies (for example, restricted roles limited by `owner_id`, `group_id`, or `assignee_id`). Previously, computing aggregates or sorted top-N pages required loading every row into Go memory and filtering in process: at 100k rows a restricted-role dashboard aggregate took ~15.7 s and ~3.1 GB of heap.

`fastygo/server` already had flat list predicates (`domain.Filter` with `eq`, `contains`, `in`, `hasAny`, `range`) pushed to SQL in `ListRecordsQuery`, but lacked:

1. Boolean predicate trees (`and`, `or`, `not`) and scalar comparison/null operators (`ne`, `lt`, `lte`, `gt`, `gte`, `isNull`) needed to express declarative access policies in SQL `WHERE`.
2. SQL-pushed `GROUP BY` and aggregate metrics (`count`, `sum`, `avg`, `min`, `max`) with group ordering and group limits.
3. Multi-field `ORDER BY ... LIMIT ... OFFSET` pushdown on `ListRecordsQuery` for table widgets without loading full collections into memory.

## Decision

### 1. Extend `domain.Filter` into a Boolean Predicate Tree

Rather than inventing a parallel predicate language, `domain.Filter` is extended additively:

- New leaf operators: `OpNe` (`"ne"`), `OpLt` (`"lt"`), `OpLte` (`"lte"`), `OpGt` (`"gt"`), `OpGte` (`"gte"`), `OpIsNull` (`"isNull"`).
- Boolean combinators: `OpAnd` (`"and"`) and `OpOr` (`"or"`) using `Children []Filter`, and `OpNot` (`"not"`) using `Child *Filter`.
- Ergonomic Go constructors (`FilterAnd`, `FilterOr`, `FilterNot`, `FilterEq`, `FilterNe`, `FilterLt`, `FilterLte`, `FilterGt`, `FilterGte`, `FilterIn`, `FilterIsNull`, `FilterContains`, `FilterHasAny`, `FilterRange`).
- Nesting depth is bounded at 32. All values are bound via parameterized SQL placeholders and all field names are validated against `^[A-Za-z][A-Za-z0-9_-]{0,63}$`.
- Two-valued `NOT` semantics: in SQL, `OpNot` wraps its child as `NOT COALESCE((child), FALSE)` (PostgreSQL) or `NOT COALESCE((child), 0)` (SQLite/MariaDB), so `NOT (eq)` over `NULL` fields evaluates to `true` identically to Go's `!matchPredicate(child, data)`. `OpNe` retains standard SQL non-null inequality (`NULL` does not match `ne`).

### 2. SQL-Pushed Aggregation (`ports.RecordAggregator`, `CoreService.Aggregate`)

An additive store interface `ports.RecordAggregator` is implemented by `sqlstore.Store` (SQLite, PostgreSQL, MariaDB) and `memory.Store`:

```go
type RecordAggregator interface {
    Aggregate(ctx context.Context, datasetID, collection string, spec domain.AggregateSpec) (domain.AggregateResult, error)
}
```

`(*service.CoreService).Aggregate` enforces dataset RBAC (`CapRecordsRead`), tenant scope, strict tenant mode, Entity v3 field/type validation, and PII capability checks (`CapPIIRead`) across every field referenced in `Where`, `GroupBy`, `Metrics`, and `OrderBy`.

Cross-driver semantics (identical across Memory, SQLite, PostgreSQL 17, and MariaDB):

- **Entity v3 validation**: When the dataset carries an Entity v3 model, unknown fields, non-numeric `sum`/`avg` targets, non-ordered `min`/`max` targets, and `json`/`manyToMany` fields in `groupBy` or `orderBy` are rejected with `domain.ErrValidation`.
- **Tenant isolation**: The tenant predicate from `ctx` is always applied in `WHERE` before filtering, grouping, and metric computation; strict mode returns `domain.ErrTenantUnconfigured`.
- **Return types & NULL/empty-set semantics**:
  - `count` -> `int64` (`0` on empty set; `COUNT(field)` counts non-null values).
  - `sum`, `avg` -> `float64` when non-null, `nil` on empty set or all-NULL input (Entity v3 `decimal` strings are cast to numeric).
  - `min`, `max` -> `float64` for numeric types, `bool` for `boolean` (via 0/1 integer normalization so PostgreSQL supports `MIN`/`MAX` on booleans), `string` (byte-wise `COLLATE "C"` / `BINARY`) for text/date/enum types, `nil` on empty set or all-NULL input.
  - Ungrouped aggregates on an empty set return 1 row (`count = 0`, other metrics `nil`); grouped aggregates on an empty set return 0 rows.
- **Deterministic group ordering & limit**: Grouped queries wrap the `GROUP BY` in a derived table with dialect-quoted aliases, sort `NULL` values last (`(col IS NULL) ASC`), break ties deterministically by remaining `GroupBy` fields ascending, and apply `LIMIT ?` (default `1000`, max `10000`).

### 3. Top-N Pushdown on `ListRecordsQuery`

`domain.ListQuery` gains two additive fields: `OrderBy []domain.SortField` and `Offset int`.

- When `OrderBy` is empty and `Offset == 0`, existing cursor-based `ORDER BY id ASC` behavior is unchanged.
- When `OrderBy` or `Offset` is set, combining with `Cursor` is rejected with `domain.ErrValidation`. Ordering is pushed directly to SQL with typed expressions, `NULLS LAST` in both ascending and descending directions, a stable byte-wise tie-breaker on public record ID (`COALESCE(r.public_id, r.id) ASC`), and SQL `LIMIT`/`OFFSET` streaming.

## Consequences

- On 100k-row restricted-role collections, `Aggregate` and Top-N `ListRecordsQuery` drop from ~15.7 s / 3.1 GB (in-memory scan) to ~269 ms / 0.70 MB heap on SQLite and ~109 ms / 0.89 MB heap on PostgreSQL 17.
- Go API only in this ADR; HTTP/MCP endpoints continue to work unchanged and may expose `Aggregate` in a future ADR if needed.
- Predicates on unindexed JSON fields still perform a filtered sequential scan inside the database engine (without loading rows into Go memory); expression indexes can be added later without changing this API.

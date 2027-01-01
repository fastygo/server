# ADR-0030: Time-Bucket Grouping on System Timestamp Columns

## Status

Accepted

## Context

ADR-0029 added SQL-pushed `Aggregate` and Top-N `ListRecordsQuery`. After `fastygo/core` moved dashboards onto that API, the restricted-role dashboard at 100k rows dropped to 2.83 s / 354 MB, but about 2.3 s and ~350 MB of that came from one trend widget over `createdAt`. `createdAt` and `updatedAt` are system columns of `fastygo_records` (`created_at`, `updated_at`), not Entity v3 data fields, and `AggregateSpec.GroupBy` rejected them, so core fell back to `StreamRecords` and bucketed in Go.

System timestamps are stored as UTC RFC3339Nano text on every SQL driver (SQLite `TEXT`, PostgreSQL `TEXT`, MariaDB `VARCHAR(64)`). RFC3339Nano omits trailing fractional zeros, so raw text order is not chronological (`"...00.5Z" < "...00Z"` because `.` < `Z`).

## Breaking change relative to d54153f

Commit d54153f made the bare names `createdAt` and `updatedAt` refer implicitly to the system columns. Several collections store ordinary data fields with those names, including the built-in media collection in `fastygo/core` and the tickets/comments preset in `fastygo/crm`. After that commit, an `ne` policy on such a data field returned records that the policy should have excluded.

System column references now require an explicit `$` prefix. Callers that used the literal strings from d54153f must change them to `$createdAt` and `$updatedAt`; callers using `domain.SystemFieldCreatedAt` and `domain.SystemFieldUpdatedAt` get the new values automatically. Default aggregate group keys change accordingly.

## Decision

### 1. `AggregateSpec.Groups`

```go
type AggregateGroup struct {
    Field  string `json:"field"`
    Bucket string `json:"bucket,omitempty"` // "", "day", "week", "month"
    Alias  string `json:"alias,omitempty"`  // key in AggregateRow.Group; default Field
}

type AggregateSpec struct {
    // ...
    GroupBy []string         `json:"groupBy,omitempty"`
    Groups  []AggregateGroup `json:"groups,omitempty"`
    // ...
}
```

The effective grouping keys are the `GroupBy` entries followed by `Groups`. `GroupBy` keeps working unchanged and may itself name `$createdAt`/`$updatedAt` (unbucketed). Buckets are `day`, `week` (ISO week, Monday 00:00 start), and `month`, all in UTC. A bucket value is the canonical RFC3339 UTC start of the bucket, for example `2026-12-28T00:00:00Z`, identical on Memory, SQLite, PostgreSQL, and MariaDB. An unbucketed system timestamp group returns the stored UTC RFC3339Nano value.

Validation (`domain.ErrValidation`): an unknown bucket; a bucket on any field other than `$createdAt`/`$updatedAt`; duplicate group keys (a `GroupBy` field or a `Groups` alias/field). `OrderBy` may reference group keys, including aliases, and is allowed when only `Groups` is set.

Without an explicit `Alias`, the group key is the field name unchanged: `$createdAt` or `$updatedAt` for system columns, and `createdAt` or `updatedAt` for data fields. This applies to both `GroupBy` and `Groups`, and to aggregate `OrderBy`. Keeping the prefix lets one query group by a system column and the same-named data field without a key collision. An explicit `Alias` replaces the default key.

### 2. System timestamp columns in filters and ordering

In `domain.Filter` predicates (aggregate `Where` and `ListQuery.Predicates`) and in `ListQuery.OrderBy`, only the names `$createdAt` and `$updatedAt` refer to the system columns. `domain.IsSystemTimeField` matches exactly these two names. Other `$`-prefixed query names are rejected.

Bare `createdAt` and `updatedAt` are ordinary data fields in predicates, grouping, and ordering. They are validated against the Entity v3 model like any other field; if the collection does not declare them, the query fails with `domain.ErrValidation`. Plain equality `ListQuery.Filters` always address data fields and reject prefixed system names in the service; use `ListQuery.Predicates` to filter system columns.

### Wire-name separation

- `fastygo/server`, `pkg/entity/entity.go`: `nameRe` (line 17) is `^[a-z][a-zA-Z0-9_-]{0,63}$`, and `ParseAndValidate` applies it to every declared field name (line 149). Attribute and attribute set names use `upstreamNameRe` in `pkg/entity/pim.go`.
- `fastygo/entity` at b17029c, `v3/application.schema.json`: `$defs/name` is `^[a-z][A-Za-z0-9]{0,39}$` (line 14); field names (line 109) and `belongsTo.foreignKey` (line 175) reference that definition. `v3/README.md` validation rule 2 states that field names and `foreignKey` names share a namespace.
- The server previously did not validate `foreignKey` names, so a model could declare a foreign key starting with `$`. `ParseAndValidate` now rejects any `foreignKey` starting with `$`, which is already invalid under the Entity v3 specification. A previously stored model with such a foreign key must be corrected before it can be queried.

- Supported operators: `eq`, `ne`, `lt`, `lte`, `gt`, `gte`, `in`, `range` (inclusive `from`, exclusive `to`), `isNull` (always false; the columns are `NOT NULL`), and boolean combinations. `contains` and `hasAny` are rejected.
- Bounds must be RFC3339 timestamps, optionally with a numeric offset or fraction; they are normalized to UTC. Other values are rejected with `domain.ErrValidation`.
- Comparisons and ordering use a fixed-width chronological key `YYYY-MM-DDTHH:MM:SS.nnnnnnnnn` computed in SQL, so fractional seconds compare correctly.

### 3. Dialect SQL

- SQLite: `substr` on the stored text for day/month; week start via `date(day, '-N days')` with `N = (strftime('%w') + 6) % 7`.
- PostgreSQL: `date_trunc(bucket, substr(col, 1, 19)::timestamp)` (the stored text is UTC, so no session time zone conversion) and `to_char`.
- MariaDB: `substr`/`CONCAT` for day/month; week start via `DATE_SUB(day, INTERVAL WEEKDAY(day) DAY)`; `CONCAT` for the sort key because `||` is logical OR.

All computation stays in the database; no rows are loaded into Go memory.

## Consequences

- The `created` trend widget can run as one `Aggregate` call instead of `StreamRecords`.
- Benchmarks (BenchmarkSQLiteTrend100k, BenchmarkPostgresTrend100k): 100k rows across two tenants, restricted-role predicate (owner = u1 OR assignee = u1 OR group = g0), createdAt trend ordered by bucket, 20 iterations x 3 runs on the development box:
  - SQLite: day ~223-238 ms/op, ~90 KB/op; month ~220-233 ms/op, ~36 KB/op.
  - PostgreSQL 17: day ~109-112 ms/op, ~88 KB/op; month ~112-131 ms/op, ~32 KB/op.
  - For comparison, the core StreamRecords fallback for this widget took ~2.3 s and ~350 MB.
- Bucket and system-timestamp expressions are not indexed; they scan the tenant's rows inside the database. Expression indexes can be added later without API changes.
- Go API only; no REST/MCP exposure in this ADR.
- `FingerprintV3` and existing signatures are unchanged.

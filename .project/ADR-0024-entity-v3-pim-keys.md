# ADR-0024: Entity v3 PIM Keys

- **Status:** Accepted
- **Date:** 2026-12-31
- **Repository:** `fastygo/server`

## Context

`smarty-cab/entity` commit `26b9d5e` adds optional Entity v3 keys: field `uniqueWith`, and collection `attributeSets`, `attributeSetField`, `attributesField` and `variantAxes`. `fastygo/server` parses and binds Entity v3 schemas in `pkg/entity`. Records are stored as JSON documents, and uniqueness is enforced by logical indexes in `fastygo_index_defs` and `fastygo_index_entries`, not by one SQL table per collection.

The fingerprint stored on a dataset is the server projection described in ADR-0011, not the upstream canonical fingerprint. Schemas that do not use the new keys must keep the same stored fingerprint, indexes and record behavior.

## Decision

- `Gate.ParseAndValidate` reads `uniqueWith`, `unique`, `foreignKey`, collection `indexes`, `attributeSets`, `attributeSetField`, `attributesField` and `variantAxes`, and rejects the combinations forbidden by the upstream contract. `unique`, `foreignKey` and `indexes` are not part of the stored projection, so a schema that already used them without the new keys keeps its stored fingerprint.
- `uniqueWith` declares uniqueness over the ordered key `[field, ...uniqueWith]`. A `belongsTo` field may be named by its field name or by its `foreignKey`. The declaring field and every listed field must not be `json` or `manyToMany`. The declaring field must not also set `unique: true`, must not list itself, and the ordered key must not repeat another `uniqueWith` key, a `unique` field, or an explicit index.
- The server ensures one unique logical index per `uniqueWith` declaration. The index name is `entity_idx_` plus the first 24 lowercase hex digits of SHA-256 over the canonical JSON `[sqlTable, [sqlColumns...], true]`, where the table and columns are the snake_case collection and stored field names. A `belongsTo` column uses its `foreignKey`. The same names are used on memory, SQLite, PostgreSQL and MariaDB. A missing or null key part is not indexed, so those rows do not conflict. An empty string is an indexed value and conflicts with the same empty string. A conflict returns `domain.ErrDuplicate`.
- Indexes are ensured when a dataset schema is created or replaced, and again before record writes so an existing dataset picks them up. When the store can list and drop indexes, schema indexes whose `entity_idx_` name is no longer declared are removed. The memory and SQL stores implement that listing and drop.
- Per-tenant uniqueness is expressed as `uniqueWith: ["tenant_id"]` on the unique field. The same value may repeat in another tenant. This closes the earlier limit that a unique index covered the whole collection.
- `attributeSets` bind typed attributes stored in the `json` field named by `attributesField`. `attributeSetField` selects the set and is required when there is more than one set. Attribute types are the scalar types string, text, integer, decimal, money, boolean, date, datetime, timestamp and enum. The same attribute name must have the same type and constraints in every set that declares it.
- Create, patch, intake and snapshot validation check attribute values against the selected set: type, required, nullable, enum options and scalar constraints. Unknown attributes are rejected with `domain.ErrValidation`. On create, defaults of the selected set, including an explicit `default: null` and falsy values such as `false` and `0`, are written to the record without replacing supplied values. If `attributesField` is absent or null and the selected set declares defaults, create stores a new object containing those defaults. If the selected set declares no defaults, an absent attribute object remains absent and a null one remains null; an explicitly supplied empty object remains an empty object. Patches do not fill attribute defaults (smarty-cab/entity e0feda9). A patch checks the supplied values, and when the patch omits the selector a value is checked against that attribute name in any set. Completeness of the merged record is checked after a patch.
- `Collection.VariantAxes` exposes the ordered variant axes as read-only metadata. Each axis must name a non-json, non-manyToMany field or an attribute declared in some set, and must not be both. Axes do not add uniqueness.
- `entity.ReferenceFingerprintV3` computes the upstream canonical fingerprint. Empty `uniqueWith`, `attributeSets` and `variantAxes` are removed, attribute sets and attributes are sorted by name, and the order of `uniqueWith` and `variantAxes` is kept. Conformance tests compare it with the frozen upstream fingerprints and with the catalog and fleet examples. The stored dataset fingerprint remains the ADR-0011 projection, and it changes only when a non-empty new key is present.
- Creating a record whose ID already exists in another tenant returns `domain.ErrNotFound` instead of `domain.ErrDuplicate`, so the duplicate does not reveal that the ID exists. The same tenant still receives `domain.ErrDuplicate`.

### Empty-string index values

- All logical indexes use the same key encoding: `uniqueWith`, single-field unique indexes declared through `IndexSpec`, and explicit composite indexes. Previously every one of them skipped an empty string, or a value normalized to an empty string. Now only a null or missing key part skips uniqueness. Non-scalar values remain unindexed, as before.
- **Breaking change:** two records with the same unique key containing an empty string conflict and return `domain.ErrDuplicate`, matching the default unique-index semantics of SQLite, PostgreSQL and MariaDB. This changes existing non-PIM unique indexes as well. The Entity v3 field declaration `unique: true` itself is still not created automatically by the server; modules and API clients declare such indexes through `IndexSpec`.
- Secondary non-unique indexes and index lookups also include empty strings. Partial indexes honor a `Where` condition whose value is an empty string. Fingerprints, index names, and keys that do not contain empty strings are unchanged. Query filters and `domain.IndexValue` keep their previous handling of empty strings.
- On the first SQL startup after the upgrade, a one-time migration backfills missing entries in existing indexes. If legacy data already contains duplicate unique keys that now collide, the migration rolls back and startup fails with `domain.ErrDuplicate`, naming the dataset, collection, index and record. The stored records are not changed. Resolve those duplicates before upgrading.

## Consequences

- Hosts can declare composite and per-tenant uniqueness and typed attributes in the Entity v3 document. No ChangeSet operations exist upstream for these keys yet.
- The stored fingerprint is still not the upstream canonical fingerprint. Use `ReferenceFingerprintV3` when comparing with `smarty-cab/entity`.
- The starter-horeca model is not in the entity repository. Its frozen fingerprint is pinned as the upstream value `3:2fff89856e0c7d3fabce533a31b13343d0669348fb44c9bf4a4857baaacddc0d`, and the copied frozen models are checked against their upstream fingerprints.

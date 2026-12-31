# ADR-0027: Entity v3 Record Validation Conformance and Portable JSON

- Status: Accepted
- Date: 2027-01-01

## Context

The `fastygo/entity` conformance suite (`tools/check.py --model-adapter`) tests Entity v3 implementations across `read`, `create`, and `patch` record modes, portable JSON wire rules (`v3/conformance/wire.json`), closed JSON sub-schemas (`v3/json-constraints.json`), defaults, nullability, relation target IDs, and duplicate `manyToMany` ID rejection.

Previously `pkg/entity` had two gaps:
1. `Gate.ParseAndValidate` required `$schema` to be present, rejecting valid Entity v3 models that omit the optional `$schema` property (such as `v3/conformance/model.json`).
2. `Model.ValidateRecord(collection, data, isPatch)` had only a boolean `isPatch` parameter, so it could not distinguish `read` (system fields required, all fields present) from `create` (system fields rejected, defaults applied), and did not enforce portable JSON parsing, closed JSON sub-schemas, or relation target/uniqueness checks.

## Decision

1. **Optional `$schema` in `Gate.ParseAndValidate`**: Accept omitted `$schema` (`""`) or `SchemaURI` (`"urn:smarty-cab:entity:3"`), while continuing to reject any other non-empty `$schema` value. This aligns `ParseAndValidate` with the Entity v3 specification.
2. **Portable JSON parser**: Export `ParsePortableJSON(raw []byte) (any, error)` and `CheckPortable(v any) error` enforcing the lossless Entity v3 JSON subset (UTF-8, duplicate object key rejection after escape decoding, no `-0`, no floats/exponents, safe integers in `[-(2^53-1), 2^53-1]`, no unpaired UTF-16 surrogates, no trailing tokens).
3. **Explicit validation modes**: Export `RecordMode` (`ModeRead`, `ModeCreate`, `ModePatch`) and `Model.ValidateRecordMode(collection string, data map[string]any, mode RecordMode) (map[string]any, error)` implementing full Entity v3 record semantics:
   - `read`: validates `id` (by collection `idStrategy`), `version` (if `versioned`), `createdAt`/`updatedAt` (if `timestamps`), and requires all declared fields;
   - `create`: rejects system fields, applies field defaults, `[]` for omitted `manyToMany`, `nil` for omitted `nullable` fields, and attribute defaults;
   - `patch`: validates present fields only and rejects system fields;
   - all modes: closed JSON sub-schema validation (14 allowed keywords + `v3/json-constraints.json` patterns and `ipv4` format), scalar bounds/lengths/decimals/dates/timestamps/ULIDs, `belongsTo` target ID strategy checks, and `manyToMany` target ID + duplicate ID checks.
4. **Backward compatibility and fingerprint stability**:
   - All newly parsed Entity v3 metadata fields on `Collection` and `Field` are tagged `json:"-"`, keeping `FingerprintV3` byte-identical for all existing models.
   - `Model.ValidateRecord(collection, data, isPatch)` remains backward compatible: it delegates to `ValidateRecordMode` for full Entity v3 models (collections with `idStrategy`) and preserves existing behavior for minimal server schemas without `idStrategy`.

## Consequences

- Existing callers of `ValidateRecord` continue to compile and pass without changes.
- Callers that previously relied on `ParseAndValidate` rejecting an omitted `$schema` should note that omitted `$schema` is now valid per Entity v3 (updated in `pkg/contract/contract_test.go`).
- `fastygo/server` passes the full `fastygo/entity` conformance suite on SQLite and PostgreSQL.

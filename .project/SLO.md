# SLO: fastygo/server

Service Level Objectives, measurable Service Level Indicators (SLIs), and release verification gates for `fastygo/server`.

## 1. Latency & Throughput Objectives (Single-Node SQLite / Local PostgreSQL)

| Operation | SLI | Target (p95) | Target (p99) |
| --- | --- | --- | --- |
| Liveness / Readiness (`GET /healthz`, `/readyz`) | Server processing time | <= 5 ms | <= 15 ms |
| Record read by ID (`GET .../records/{id}`) | Server processing time | <= 10 ms | <= 25 ms |
| Filtered collection list (<= 100 rows) | Server processing time | <= 25 ms | <= 60 ms |
| Record create / patch (`POST` / `PATCH`) | Validation + commit time | <= 25 ms | <= 60 ms |
| Entity v3 `Gate` + `FingerprintV3` validation | Offline validation time | <= 15 ms | <= 40 ms |
| Snapshot export / validate+apply (1,000 records) | End-to-end execution | <= 250 ms | <= 600 ms |
| MCP JSON-RPC `tools/call` overhead over service | Adapter overhead | <= 5 ms | <= 15 ms |

## 2. Correctness, Determinism & Data Integrity Objectives

- **Zero Schema Drift:** 100% of startup `bind()` checks fail closed if active database projection does not match the model's `3:<sha256>` fingerprint.
- **Atomic Snapshot Apply:** 0 partial writes on invalid snapshot import; `Snapshot.Validate()` failure leaves the target dataset byte-for-byte unchanged.
- **Tombstone Propagation:** 100% of record deletions emit monotonic `tombstones` and converge cleanly across delta-sync runs without resurrecting deleted records.
- **Framework Isolation:** 100% of HTTP and MCP tests run directly against standard `net/http` `http.Handler` without requiring a running host framework.
- **Idempotent Mutation Intake:** Duplicate `MutationBinding` submissions with the same `idempotencyKey` produce 0 duplicate records.
- **SQLite / PostgreSQL Parity:** 100% of `ports` contract tests pass identically against Memory, SQLite, and PostgreSQL drivers.
- **Deterministic Fingerprint & OpenAPI:** Identical Entity v3 models always produce identical `3:<sha256>` fingerprints and byte-identical OpenAPI documents.

## 3. Security & Privacy Objectives

- **PII Boundary on MCP:** 100% of PII-scoped collections/fields are denied under default MCP agent scopes (verified by automated negative tests).
- **Secret Scrubbing:** 0 credentials, bearer tokens, or password hashes appear in HTTP responses, MCP outputs, error strings, or structured logs.
- **Fail-Closed Auth:** In online mode, missing or invalid credentials return `401`/`403` on 100% of protected routes.

## 4. Availability & Operational Objectives

- **Cold Start (Standalone Binary):** <= 200 ms from process start to `/readyz == 200` on local SQLite.
- **Graceful Shutdown:** 100% of in-flight HTTP/MCP requests drain cleanly within 5 s on `SIGTERM`/`SIGINT` with zero corrupted SQLite WAL state.
- **Binary Footprint:** Single self-contained static Go binary with zero external runtime interpreters.

## 5. TDD & Push-Gate Quality Objectives

Every commit to `main` MUST pass `scripts/push-gate.sh`:
1. `go test -race ./...` — 100% green, zero race conditions.
2. `go vet ./...` — 0 warnings.
3. Entity v3 conformance suite (`smarty-cab/entity` v3 vectors) — 100% pass.
4. Coverage target: >= 85% line coverage on `domain`, `entity`, `service`, and `ports` contract packages.
5. English-only check: 0 non-English comments, identifiers, or docs in the repository.

# ADR-0001: Agnostic Server Core & Deployment Topologies

- **Status:** Accepted
- **Date:** 2026-12-28
- **Repository:** `fastygo/server`

## Context

Separate server implementations previously emerged across website builders, SSR starters, and application prototypes (`buildytech/server`, `buildytech/starter`, `fastygo/laravel-starter`). Duplicating routing, schema validation, persistence plumbing, auth middleware, and MCP handlers across repositories violates DRY, drifts across releases, and makes cross-product data exchange (sites, personal cabinets, CMS, CRM) brittle.

## Decision

`fastygo/server` is the **single headless, client-agnostic server core** written in Go on top of `fastygo/framework` (Laravel Go) and `smarty-cab/entity` (Entity v3). It contains **only business infrastructure, schema runtime, persistence ports, transport adapters (HTTP + MCP), and security primitives — zero UI**.

### 1. Deployment Topologies (One Module, Multiple Wiring Modes)

`fastygo/server` MUST be importable as a Go library and runnable as a standalone single binary without code forks:

1. **Embedded in an SSR Starter:** mounted directly into a starter's Laravel Go router (`server.Mount(app, cfg)`), sharing process, database handle, and single-binary deployment.
2. **Standalone Headless API + SPA / Thin Client:** serves REST + `/mcp` for Svelte/web SPAs, native desktop thin clients, CLI tools, or mobile apps.
3. **Embedded in a Domain Server (`fastygo/cms`, `fastygo/crm`):** hosts one or more domain packs registered via explicit module interfaces.
4. **Central Multi-Site Hub:** runs as a central backend managing multiple isolated `Dataset` instances across a fleet of sites, cabinets, CMS instances, and CRM clients.

### 2. Engineering Principles (DRY, KISS, SOLID, TDD, OOP)

- **DRY:** One `CoreService` layer owns validation, authorization, persistence orchestration, and event emission. HTTP handlers and MCP tool handlers are thin transport adapters calling the same service methods.
- **KISS:** Standard library + `fastygo/framework` first; zero reflection-heavy ORMs, zero speculative microservices, zero hidden global state.
- **SOLID:**
  - *Single Responsibility:* separate `domain` (value objects & invariants), `entity` (Entity v3 gate, fingerprint, projection), `ports` (storage, media, auth, event bus), `service` (use-cases), `httpapi` (REST), and `mcp` (JSON-RPC 2.0).
  - *Open/Closed:* domain packs (`Module`), storage drivers (`SQLite`, `PostgreSQL`, `Memory`), and sync adapters register through explicit Go interfaces without modifying core files.
  - *Liskov Substitution:* every `Store` implementation (in-memory, SQLite, PostgreSQL) passes the exact same contract test suite.
  - *Interface Segregation:* small, focused ports (`RecordStore`, `DatasetStore`, `SnapshotStore`, `MediaStore`, `JobQueue`, `PrincipalResolver`, `EventSink`) rather than one god interface.
  - *Composable `Module` Contract:* domain packs (`fastygo/cms`, `fastygo/crm`) implement `ports.Module`, registering Entity v3 blueprints, custom non-CRUD domain actions (`publish`, `rollback`, `intake.promote`, `stage.transition`), custom MCP tools, and background workers on `JobQueue` without modifying server core.
  - *Framework Isolation (`http.Handler` boundary):* `httpapi` exposes a pure standard-library `net/http` `http.Handler`. Mounting into Laravel Go (`fastygo/framework`) goes through a thin `mount` adapter (`server.Mount(app, cfg)`), insulating core business logic and tests from beta framework breaking changes.
  - *Dependency Inversion:* services depend only on `ports` interfaces; concrete drivers are wired exclusively in the composition root (`cmd/server` or host starter).
- **OOP in Go:** encapsulated structs with unexported fields, validated constructors (`NewX(...) (X, error)`), explicit value-object `Validate() error` methods, and composition over inheritance.
- **TDD:** Every contract, gate rule, store driver, HTTP route, and MCP tool is specified by failing tests first (unit + store contract tests + HTTP/MCP integration tests + Entity v3 conformance vectors).

### 3. Language & Repository Hygiene

- All code, comments, identifiers, commits, ADRs, and SLOs MUST be in English. Localization packs belong exclusively to client/application layers.
- Direct commits to `main` (no branches, no PRs) gated by a single deterministic verification script (`scripts/push-gate.sh`).

## Consequences

- `fastygo/cms`, `fastygo/crm`, and starters stop re-implementing Entity v3, auth, or MCP plumbing.
- Adding a new deployment mode requires only wiring a new composition root, never modifying core logic.

# ADR-0012: CI and Cross-Repo Integration

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

The push gate and the live database suites only ran on developer machines, and core changes could break the domain packs unnoticed.

## Decision

- `.github/workflows/ci.yml` runs `scripts/push-gate.sh` on every push to `main` with PostgreSQL and MariaDB service containers, and fails if a live suite is skipped.
- `integration/` is a separate Go module that runs cms and crm on one server. `scripts/integration.sh` runs it and the cms and crm suites against the current server checkout.
- `.github/workflows/integration.yml` checks out the private cms and crm repositories with the `FASTYGO_CI_TOKEN` secret.
- `.github/workflows/load.yml` runs the load test on demand.

## Consequences

- Cross-repo CI needs a read-only token for the private repositories. Without it the integration job fails with an explicit error.

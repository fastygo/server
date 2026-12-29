# ADR-0005: Dataset-Scoped RBAC

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

A single online bearer token previously granted every capability on every dataset, and write responses could expose PII.

## Decision

- `domain.ScopedPrincipal` maps datasets to `read`, `write`, or `admin` roles. `pii.read` is a separate opt-in per grant. `*` covers all datasets.
- `CoreService` checks every operation against the target dataset. `ListDatasets` returns only visible datasets.
- Online REST and MCP resolve credentials from `httpapi.Config.Credentials` or `BearerToken` plus `BearerGrants`. A token without grants has no access. The CLI refuses to start online without grants.
- Online MCP is capped to the default agent capabilities unless a credential sets `mcpFullAccess`. MCP only dispatches declared module tools.
- Offline mode keeps `OfflinePrincipal` for REST and the PII-safe agent for MCP.
- PII is stripped from create, patch, intake, and action results. Mutating module actions run on complete records and their results are redacted. Snapshots of datasets containing PII require `pii.read`.
- `MutationBinding.AllowedFields` is enforced on intake.

## Consequences

- Hosts that relied on an all-powerful `BearerToken` must now declare grants.
- Unscoped `TokenPrincipal` remains available for in-process callers and keeps global capabilities.
- Mutating modules must return records as `domain.Record` values so redaction can find them.

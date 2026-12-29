# ADR-0019: Startup Check for Module Mounts

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/server`

## Context

A host that forgot `MountModule` ran modules without indexes or write guards. The re-audit measured CMS route lookup on 10,000 pages at 71.6 ms unmounted versus 0.176 ms mounted.

## Decision

- `CoreService.MissingMounts` lists compatible dataset and module pairs that are not mounted.
- `mount.CheckMounts` turns that list into a startup error.
- `mount.Mount` logs a warning when mounts are missing.
- `CoreService.RequireMounts` rejects actions of dataset modules on datasets where they are not mounted.

## Consequences

- Hosts call `MountModules`, then `CheckMounts`, and enable `RequireMounts` before serving.
- Unmounted use stays possible for tests and tools that do not opt in.

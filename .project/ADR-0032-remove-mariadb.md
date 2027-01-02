# ADR-0032: Remove MariaDB Support

- **Status:** Accepted
- **Date:** 2027-01-02
- **Repository:** `fastygo/server`

## Context

MariaDB support removed before freeze; supported stores are SQLite and PostgreSQL; reason: no consumer, because fastygo/core meta rejects MariaDB, and the CI/storetest cost on every sqlstore change.

## Decision

Remove the MariaDB/MySQL driver (`pkg/store/mariadb`), the `github.com/go-sql-driver/mysql` dependency, the MariaDB dialect branches in `pkg/store/sqlstore`, and the corresponding tests, benchmarks, CI service container, and documentation.

The supported stores are:

- memory: `memory://`
- SQLite: `sqlite://...`
- PostgreSQL: `postgres://...` and `postgresql://...`

`factory.Open` now rejects `mariadb://` and `mysql://` DSNs with `domain.ErrValidation`. Data stored in the removed driver must be migrated to SQLite or PostgreSQL with a previous revision before upgrading.

## Dialect abstraction

`sqlstore.Dialect` remains an extension interface. It keeps the SQLite and PostgreSQL drivers in separate packages, so importing one driver does not import the other, and it is part of the public `sqlstore.New` API. Replacing it would break that API without removing the SQL differences between the two remaining drivers.

This supersedes the MariaDB parts of ADR-0004.

Internal SQL generation no longer carries the removed driver's constant fragments or collation cleanup. The public API of the remaining packages is unchanged.

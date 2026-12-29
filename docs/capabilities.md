# fastygo Capability Matrix

## Features

| Feature | server | cms | crm |
| --- | --- | --- | --- |
| Entity v3 schema validation | Yes | Uses core | Uses core |
| Generic CRUD over REST and MCP | Yes | Uses core | Uses core |
| Dataset-scoped RBAC and PII redaction | Yes | Inherits | Inherits |
| Transactional writes | Yes | Required | Required |
| Idempotent intake | Yes | No | Uses core |
| Snapshots and tombstones | Yes | Uses core | Uses core |
| Sync conflict detection | Yes | Uses core | Uses core |
| Causal sync with field merge | Yes | Uses core | Uses core |
| Local change cursor for imported changes | Yes | Uses core | Uses core |
| Migration of unresolved sync conflicts | Yes | Uses core | Uses core |
| Limited concurrent full snapshot exports | Yes | Uses core | Uses core |
| Indexes and pagination | Yes | Slug, redirect, navigation | Dedupe, timeline, stale scan |
| Transactional outbox events | Yes | Content events | Promotion events |
| Write guards when mounted | Enforces | Status, slug, revisions | Stage, pipeline, audit |
| Schema compatibility check | Enforces | Yes | Yes |
| Startup mount check | Enforces when enabled | Checked | Checked |
| Presets | No | site | sales, support, inbox |

## Storage drivers

| Driver | Durable | Multi-process | Indexes | Leased queue | Live tests |
| --- | --- | --- | --- | --- | --- |
| memory | No | No | Yes | Yes | Always |
| sqlite | Yes | Limited | Yes | Yes | Always |
| postgres | Yes | Yes | Yes | Yes | `FASTYGO_TEST_POSTGRES_DSN` |
| mariadb | Yes | Yes | Yes | Yes | `FASTYGO_TEST_MARIADB_DSN` |

## Roles

| Capability | read | write | admin | Default MCP agent |
| --- | --- | --- | --- | --- |
| `schema.read` | Yes | Yes | Yes | Yes |
| `records.read` | Yes | Yes | Yes | Yes |
| `records.write` | No | Yes | Yes | Yes |
| `actions.execute` | No | Yes | Yes | Yes |
| `mutation.intake` | No | Yes | Yes | No |
| `schema.write` | No | No | Yes | No |
| `snapshot.read` | No | No | Yes | No |
| `snapshot.write` | No | No | Yes | No |
| `pii.read` | Opt-in | Opt-in | Opt-in | No |

`pii.read` is added per grant with `"pii": true`. Online MCP calls are limited to the default agent capabilities unless the credential sets `mcpFullAccess`.

## Operations

| Operation | Capability |
| --- | --- |
| Create dataset, change schema, create index, bind intake, mount module | `schema.write` |
| List, get, and query records | `records.read` |
| Create, patch, and delete records | `records.write` |
| Submit intake | `mutation.intake` |
| Export snapshot, list sync conflicts | `snapshot.read` |
| Apply snapshot, resolve sync conflicts | `snapshot.write` |
| Inspect and retry dead jobs | `schema.write` |
| `cms.routes.resolve`, `cms.tree.build` | `records.read` |
| `cms.publish`, `cms.unpublish`, `cms.transition`, `cms.rollback`, `cms.slug.rename` | `records.write` |
| `crm.stale.scan`, `crm.timeline.list` | `records.read` |
| `crm.intake.promote`, `crm.stage.transition` | `records.write` |
| `crm.intake.bind` | `schema.write` |

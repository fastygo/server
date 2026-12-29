# Performance

Opt-in measurements. Run them with `FASTYGO_LOAD_TEST=1`; `FASTYGO_LOAD_DSN` selects the database.

```sh
FASTYGO_LOAD_TEST=1 go test -count=1 -run TestLoadHTTP -v ./pkg/httpapi
FASTYGO_LOAD_TEST=1 go test -count=1 -run TestLoadConcurrentDatasets -v ./pkg/store/factory
FASTYGO_LOAD_TEST=1 go test -count=1 -run TestLoad100k -v ./pkg/store/factory
```

The numbers below come from one 8-core Linux machine on 2026-12-29. PostgreSQL 17 and MariaDB 11.8 ran locally with relaxed durability settings, so compare runs on the same setup rather than reading these as guarantees.

## HTTP API

`TestLoadHTTP` sends authenticated REST requests over a real HTTP connection with 8 concurrent clients. One dataset holds 10,000 records; writes are spread over 7 other datasets.

| Operation | SQLite req/s | SQLite p50 / p95 / p99 | PostgreSQL req/s | PostgreSQL p50 / p95 / p99 | MariaDB req/s | MariaDB p50 / p95 / p99 |
| --- | ---: | --- | ---: | --- | ---: | --- |
| GET record | 8,710 | 0.79 / 1.93 / 2.71 ms | 8,770 | 0.52 / 3.87 / 5.74 ms | 8,646 | 0.81 / 1.67 / 2.45 ms |
| GET filtered page (50) | 1,013 | 7.46 / 13.72 / 17.43 ms | 2,147 | 3.23 / 7.45 / 11.79 ms | 1,438 | 5.31 / 8.49 / 11.50 ms |
| POST record | 2,957 | 2.35 / 5.68 / 7.61 ms | 6,294 | 1.07 / 2.00 / 5.34 ms | 3,267 | 2.34 / 3.49 / 4.58 ms |
| PATCH record | 2,711 | 2.70 / 5.61 / 7.89 ms | 5,357 | 1.31 / 2.30 / 4.26 ms | 2,865 | 2.66 / 4.02 / 5.17 ms |
| GET snapshot (10,000) | 24 | 275 / 595 ms | 67 | 118 / 130 ms | 70 | 106 / 128 ms |

A cold PostgreSQL run on a freshly filled table reached only 246 req/s for filtered pages until table statistics were collected.

## Concurrent writes across datasets

`TestLoadConcurrentDatasets` writes 1,600 records over 8 datasets in parallel. "Unit" is a read-then-write transaction scoped to one dataset.

| Database | Mode | Global lock | Per-dataset lock |
| --- | --- | ---: | ---: |
| PostgreSQL | Single write | 2,074/s | 9,061/s |
| PostgreSQL | Unit | 644/s | 1,716/s |
| MariaDB | Single write | 1,231/s | 4,951/s |
| MariaDB | Unit | 547/s | 1,629/s |

## Concurrent full snapshot exports

`TestLoadSnapshotExports` runs 8 readers of single records for 5 seconds while 8 clients continuously request full snapshots of the same 10,000-record SQLite dataset.

| Export limit | Reads req/s | Read p50 / p95 / p99 | Exports/s |
| --- | ---: | --- | ---: |
| No exports | 8,431 | 0.81 / 2.06 / 2.91 ms | 0 |
| Unlimited | 11 | 567 / 1,705 / 2,000 ms | 24.3 |
| 2 | 69 | 81.4 / 304.9 / 456.7 ms | 25.3 |
| 1 (default) | 2,739 | 0.94 / 4.78 / 45.5 ms | 15.0 |

`httpapi.Config.MaxSnapshotExports` and `-max-snapshot-exports` set the limit. Further full exports wait for a slot; delta exports are not limited.

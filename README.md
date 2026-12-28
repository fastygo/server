# fastygo/server

Headless, client-agnostic Go server core built for **Laravel Go + Entity v3 (`urn:smarty-cab:entity:3`) + REST API + MCP (JSON-RPC 2.0) + Schema Runtime**.

Zero UI, zero hardcoded domain collections. Importable as a Go library (embedded in SSR starters, `fastygo/cms`, or `fastygo/crm`) or runnable as a standalone single binary.

## Architecture & SLOs

See [`.project/README.md`](./.project/README.md) for ADRs and SLOs.

## Verification

```bash
bash scripts/push-gate.sh
```

## Quickstart

```bash
go run ./cmd/fastygo-server --listen 127.0.0.1:8080 --offline
```

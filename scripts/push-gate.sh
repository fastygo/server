#!/usr/bin/env bash
set -euo pipefail
echo "==> English-only check"
bash scripts/check-english.sh
echo "==> go vet"
go vet ./...
echo "==> go test -race -cover"
go test -race -cover ./...
echo "==> go build ./cmd/fastygo-server"
go build -o /tmp/fastygo-server-check ./cmd/fastygo-server
rm -f /tmp/fastygo-server-check
echo "OK: push-gate passed."

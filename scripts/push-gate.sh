#!/usr/bin/env bash
set -euo pipefail
echo "==> English-only check"
bash scripts/check-english.sh
echo "==> Documentation check"
python3 scripts/check-docs.py
echo "==> go vet"
go vet ./...
echo "==> go test -race -cover"
go test -race -cover ./...
echo "==> pkg/store aggregate coverage gate (>= 85%)"
go test -race -coverpkg=./pkg/store/memory,./pkg/store/sqlstore,./pkg/store/sqlite,./pkg/store/migrate,./pkg/store/factory -coverprofile=/tmp/fastygo-store.cov ./pkg/store/...
TOTAL=$(go tool cover -func=/tmp/fastygo-store.cov | awk '/^total:/ {gsub("%","",$3); print $3}')
rm -f /tmp/fastygo-store.cov
echo "pkg/store core coverage: ${TOTAL}%"
python3 -c "import sys; v=float('${TOTAL}'); sys.exit(0 if v >= 85.0 else 1)" || {
  echo "FAIL: pkg/store coverage ${TOTAL}% < 85.0%"
  exit 1
}
echo "==> go build ./cmd/fastygo-server"
go build -o /tmp/fastygo-server-check ./cmd/fastygo-server
rm -f /tmp/fastygo-server-check
echo "OK: push-gate passed."

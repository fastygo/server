#!/usr/bin/env bash
# Runs the cross-repo integration tests against sibling cms and crm checkouts.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
cms=$(cd "${FASTYGO_CMS_DIR:-$root/../cms}" && pwd)
crm=$(cd "${FASTYGO_CRM_DIR:-$root/../crm}" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp "$root"/integration/* "$work"/
export GOWORK=off GOFLAGS=-mod=mod GOPRIVATE=github.com/fastygo
cd "$work"
go mod edit -replace "github.com/fastygo/server=$root" -replace "github.com/fastygo/cms=$cms" -replace "github.com/fastygo/crm=$crm"
go mod tidy
go test -race -count=1 ./...
for repo in "$cms" "$crm"; do
  echo "==> $repo against server HEAD"
  mod="$work/$(basename "$repo").mod"
  cp "$repo/go.mod" "$mod"
  cp "$repo/go.sum" "${mod%.mod}.sum"
  go mod edit -replace "github.com/fastygo/server=$root" "$mod"
  (cd "$repo" && go test -count=1 -modfile="$mod" ./...)
done

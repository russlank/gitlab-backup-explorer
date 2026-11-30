#!/usr/bin/env bash
# Quality gates for glbe. The same script runs locally (make gates),
# on GitHub Actions and on Woodpecker CI, so all three agree.
#
# Usage: ci/gates.sh [--no-race] [--no-network]
#   --no-race     skip the race detector (needs cgo; not available everywhere)
#   --no-network  skip gates that download tools (staticcheck, govulncheck)
set -euo pipefail
cd "$(dirname "$0")/.."

# Pinned tool versions; update deliberately.
STATICCHECK_VERSION="v0.8.2"   # honnef.co/go/tools
GOVULNCHECK_VERSION="v1.10.0"  # golang.org/x/vuln

race=1
network=1
for arg in "$@"; do
  case "$arg" in
    --no-race) race=0 ;;
    --no-network) network=0 ;;
    *) echo "unknown option: $arg" >&2; exit 2 ;;
  esac
done

step() { printf '\n== %s\n' "$1"; }

step "toolchain"
go version

step "format (gofmt)"
unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then
  echo "files need gofmt:" >&2
  echo "$unformatted" >&2
  exit 1
fi

step "module hygiene (go mod tidy -diff)"
go mod tidy -diff

step "static analysis (go vet)"
go vet ./...

if [ "$network" = 1 ]; then
  step "static analysis (staticcheck $STATICCHECK_VERSION)"
  go run "honnef.co/go/tools/cmd/staticcheck@$STATICCHECK_VERSION" ./...
fi

step "tests"
if [ "$race" = 1 ]; then
  CGO_ENABLED=1 go test -count=1 -race ./...
else
  go test -count=1 ./...
fi

step "build"
CGO_ENABLED=0 go build -trimpath -o /dev/null ./cmd/glbe

if [ "$network" = 1 ]; then
  step "vulnerabilities (govulncheck $GOVULNCHECK_VERSION)"
  go run "golang.org/x/vuln/cmd/govulncheck@$GOVULNCHECK_VERSION" ./...
fi

step "all gates passed"

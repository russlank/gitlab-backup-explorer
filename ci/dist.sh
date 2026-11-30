#!/usr/bin/env bash
# Cross-compile release binaries and a SHA256SUMS manifest into dist/.
#
# Usage: ci/dist.sh [version]
#   version defaults to $VERSION, then `git describe --tags --always --dirty`.
# Output: dist/glbe_<version>_<os>_<arch>[.exe] and dist/SHA256SUMS
set -euo pipefail
cd "$(dirname "$0")/.."

PLATFORMS="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64"
MODULE="github.com/russlank/gitlab-backup-explorer"

version="${1:-${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || true)}}"
version="${version:-dev}"
version="${version#v}"
commit="${COMMIT:-$(git rev-parse --verify -q HEAD 2>/dev/null || true)}"
commit="${commit:-unknown}"
date="${DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
ldflags="-s -w -X $MODULE/internal/buildinfo.Version=$version -X $MODULE/internal/buildinfo.Commit=$commit -X $MODULE/internal/buildinfo.Date=$date"

rm -rf dist
mkdir -p dist
for platform in $PLATFORMS; do
  os="${platform%/*}"
  arch="${platform#*/}"
  ext=""
  [ "$os" = windows ] && ext=".exe"
  out="dist/glbe_${version}_${os}_${arch}${ext}"
  echo "building $out"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "$ldflags" -o "$out" ./cmd/glbe
  [ -s "$out" ] || { echo "missing output: $out" >&2; exit 1; }
done

(cd dist && sha256sum glbe_* > SHA256SUMS)
cat dist/SHA256SUMS

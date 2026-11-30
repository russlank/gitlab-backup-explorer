#!/usr/bin/env bash
# Run every Go fuzz target for a fixed time. Used by `make fuzz`, the
# scheduled GitHub Actions workflow and the Woodpecker cron pipeline.
#
# Usage: ci/fuzz.sh [duration]     (default 60s per target, Go duration syntax)
# A failing input is written to <package>/testdata/fuzz/<Target>/ and the
# script exits 1; commit that file as a regression input after fixing.
set -euo pipefail
cd "$(dirname "$0")/.."

duration="${1:-60s}"
failed=0
count=0
for pkg in $(go list ./...); do
  for target in $(go test -list '^Fuzz' "$pkg" | grep '^Fuzz' || true); do
    count=$((count + 1))
    printf '\n== %s %s (%s)\n' "${pkg#github.com/russlank/gitlab-backup-explorer/}" "$target" "$duration"
    if ! go test -run='^$' -fuzz="^${target}\$" -fuzztime="$duration" "$pkg"; then
      failed=$((failed + 1))
    fi
  done
done
printf '\n== %d fuzz target(s), %d failed\n' "$count" "$failed"
[ "$count" -gt 0 ] || { echo "no fuzz targets found" >&2; exit 1; }
[ "$failed" -eq 0 ]

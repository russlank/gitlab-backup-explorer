# Development Guide

Document id: `glbe-development-v1`

Status: `active`

Last updated: `2026-11-30`

Onboarding, build, test, CI and release in one place.

## Setup

- Go: the version in `go.mod` (`toolchain` line); with `GOTOOLCHAIN=auto`
  (the default) the right toolchain is downloaded automatically.
- Git 2.31+ (2.43 tested; integration tests and recovery commands).
- Bash and Make for helper targets; a C compiler for the race detector.

```bash
git clone <repository-url> && cd gitlab-backup-explorer
make gates       # everything CI checks
make build && ./bin/glbe version
```

## Layout and rules

- `cmd/glbe/main.go` only wires signals and calls `internal/cli`.
- All implementation lives under `internal/`; there is no public Go API.
- `internal/gitexec` is the only package allowed to start `git`; never through
  a shell.
- Errors carry context (`fmt.Errorf("open manifest %s: %w", path, err)`);
  I/O functions take `context.Context` first.
- Each behavior change updates [cli.md](cli.md) or
  [architecture.md](architecture.md) in the same change.

## Tests

| Kind | Where | Command |
|---|---|---|
| Unit, table-driven | `*_test.go` next to the code | `go test ./...` |
| Race | all packages | `make race` |
| Fuzz (parsers of untrusted input) | `Fuzz*` functions, corpus in `testdata/fuzz/` | `go test -run=^$ -fuzz=FuzzName -fuzztime=30s ./internal/<pkg>` |
| Integration | synthetic backups from `internal/testfixture` (real `git bundle create` output, manifests, Ruby-tagged metadata, gzip dump) | `go test ./...` (needs Git; skipped without it) |
| Real backup (opt-in, local only) | skipped unless `GLBE_REAL_BACKUP` is set; prints aggregates only | `GLBE_REAL_BACKUP=/path/to/backup.tar GLBE_REAL_BACKUP_EXPECT="total=…,ok=…" go test -run TestRealBackup -v ./internal/inventory` |
| Real backup recovery (opt-in, slow) | verifies every repository, extracts and clones a sample into a temporary directory | `GLBE_REAL_BACKUP=… GLBE_REAL_BACKUP_RECOVERY=1 go test -timeout 30m -run TestRealBackupRecovery -v ./internal/recovery` |

**Never commit real backups or anything derived from them** (repository
content, dump rows, project names). They contain private code and personal
data. Test fixtures are generated from synthetic repositories; `.gitignore`
blocks `*.tar`, `*.sql.gz` and `*.bundle` outside `testdata/`.

## CI

One script, [../ci/gates.sh](../ci/gates.sh), defines the gates and runs
identically everywhere:

| Gate | Command |
|---|---|
| format | `gofmt -l .` must be empty |
| module hygiene | `go mod tidy -diff` |
| static analysis | `go vet ./...`, `staticcheck` (pinned in the script) |
| tests | `go test -count=1 -race ./...` |
| build | `go build -trimpath ./cmd/glbe` |
| vulnerabilities | `govulncheck` (pinned in the script) |

| Provider | Files | Runs |
|---|---|---|
| GitHub Actions | `.github/workflows/ci.yml` | gates + release build check on Linux; unit tests on macOS and Windows |
| GitHub Actions | `.github/workflows/release.yml` | on `v*.*.*` tags: gates, binaries, GitHub release |
| Woodpecker | `.woodpecker/ci.yaml` | gates + release build check |
| Woodpecker | `.woodpecker/release.yaml` | on `v*` tags: gates and binaries |

Keep the Woodpecker image tag (`golang:<version>`) equal to the `toolchain`
line in `go.mod`; GitHub reads `go.mod` directly. Offline: `make gates-offline`
skips the gates that download tools.

## Release

1. Update [../CHANGELOG.md](../CHANGELOG.md); move entries from *Unreleased*
   to the new version.
2. Run `make gates dist` locally.
3. Create an annotated tag `vX.Y.Z` whose message lists the delivered
   capabilities and known limitations; push it.
4. GitHub Actions publishes the release with binaries
   `glbe_<version>_<os>_<arch>[.exe]` and `SHA256SUMS`.

Versions: `0.y.z` while the CLI contract may still change; from `1.0.0`
on, breaking CLI or JSON changes need a major version.

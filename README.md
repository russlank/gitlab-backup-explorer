# gitlab-backup-explorer (`glbe`)

Explore, inspect, verify and recover individual Git repositories from GitLab
backup archives — offline, without a running GitLab instance or PostgreSQL,
and without unpacking the whole archive.

> **Status: pre-release (0.1 in preparation).** All commands work; see
> [doc/cli.md](doc/cli.md) for the contract and
> [doc/compatibility.md](doc/compatibility.md) for what is supported.

## Why

A GitLab backup (`<id>_gitlab_backup.tar`) stores repositories as Git bundles
under hashed paths such as `@hashed/4e/07/4e07…`, and names them only in a
PostgreSQL dump. Restoring one repository normally means standing up a GitLab
instance of exactly the same version. `glbe` reads the archive in place, maps
hashed paths to project names from the dump, and rebuilds selected
repositories as verified bare Git repositories or bundles.

## Usage

```bash
glbe info    backup.tar                                   # backup metadata and contents
glbe list    backup.tar --match 'group/**'                # repositories with names, kinds, states
glbe show    backup.tar --project group/api               # one repository in detail
glbe list    backup.tar --state empty,orphan --json        # machine-readable
glbe extract backup.tar --project group/api --output ./recovered
glbe extract backup.tar --match 'group/**' --with-wiki --output ./recovered --dry-run
glbe extract backup.tar --all --refs heads-tags --output ./recovered --workers 4
glbe extract backup.tar --id 159 --format bundle --output ./bundles
glbe verify  backup.tar --all --kind all --workers 4      # prove recoverability, write nothing
```

Scope of the first release: uncompressed TAR backups written by recent GitLab
versions (manifest repository layout), full (non-incremental) backups stored
in the archive, SHA-1 repositories. Unsupported inputs are detected and
refused with a clear message. `glbe` never modifies the backup, never executes
SQL or hooks, and never contacts the network.

## Build and test

Requirements: Go (version in `go.mod`; the toolchain is downloaded
automatically), Git 2.31 or newer (2.43 tested) for recovery commands, Bash and Make for the
helper targets.

```bash
make build          # bin/glbe with version metadata
make test           # unit tests
make gates          # all CI quality gates (format, tidy, vet, staticcheck, race tests, build, govulncheck)
make dist           # cross-compiled binaries and SHA256SUMS in dist/
./bin/glbe version
```

## Documentation

| Document | Content |
|---|---|
| [doc/cli.md](doc/cli.md) | Commands, selectors, output formats, JSON, exit codes |
| [doc/architecture.md](doc/architecture.md) | Backup format, components, recovery pipeline, design decisions |
| [doc/compatibility.md](doc/compatibility.md) | Supported GitLab versions and backup kinds |
| [doc/development.md](doc/development.md) | Onboarding, build, tests, fixtures, CI, release |
| [SECURITY.md](SECURITY.md) | Threat model summary and vulnerability reporting |
| [CONTRIBUTING.md](CONTRIBUTING.md) | How to contribute |
| [CHANGELOG.md](CHANGELOG.md) | Release notes |

## Versioning and license

Releases follow [Semantic Versioning](https://semver.org/) with tags `vX.Y.Z`.
The CLI exit codes and the JSON `schema_version` are part of the public
contract. `glbe version` prints version, commit and build date.

License: [MIT](LICENSE).

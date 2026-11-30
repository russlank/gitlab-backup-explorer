# gitlab-backup-explorer (`glbe`)

Explore, verify and recover individual Git repositories from GitLab backup
archives — offline, without a running GitLab instance or PostgreSQL, and
without unpacking the whole archive.

```mermaid
flowchart LR
    tar[("GitLab backup<br/>*_gitlab_backup.tar")] --> glbe["glbe<br/>reads the archive in place"]
    glbe --> explore["info · list · show<br/>what is in the backup,<br/>with project names"]
    glbe --> extract["extract<br/>verified bare repositories<br/>or bundles"]
    glbe --> verify["verify<br/>prove every repository<br/>can be recovered"]
```

## Why

A GitLab backup stores each repository as a Git bundle under a hashed path
such as `@hashed/4e/07/4e07…`; the project names exist only inside a
PostgreSQL dump in the same archive. Restoring a single repository normally
means standing up a GitLab instance of exactly the same version.

`glbe` indexes the archive in place (a 7 GB backup in about 15 ms), maps
hashed paths to project names by parsing the dump without executing it, and
rebuilds selected repositories with native Git — checked with
`git fsck --full --strict` and against the refs recorded in the backup before
anything is published.

## Install

Download a binary for Linux, macOS or Windows from the
[releases page](https://github.com/russlank/gitlab-backup-explorer/releases)
and check it against `SHA256SUMS`:

```bash
sha256sum --check --ignore-missing SHA256SUMS
chmod +x glbe_*_linux_amd64 && mv glbe_*_linux_amd64 ~/.local/bin/glbe
```

Or build with Go (version in `go.mod`):

```bash
go install github.com/russlank/gitlab-backup-explorer/cmd/glbe@latest
```

`extract` and `verify` need Git 2.31 or newer on `PATH`; `info`, `list` and
`show` need nothing else.

## Quick start

```bash
glbe info  backup.tar                          # what is in the backup
glbe list  backup.tar --match 'group/**'       # repositories with names, kinds and states
glbe show  backup.tar --project group/api      # one repository in detail

glbe extract backup.tar --project group/api --with-wiki --output ./recovered
git clone ./recovered/group/api.git            # an ordinary bare repository

glbe verify backup.tar --all --kind all --workers 4   # check the whole backup, write nothing
```

Example (`info` on a small synthetic backup):

```text
Backup ID:                 1700000000_2026_01_01_19.5.0
GitLab version:            19.5.0
Backup kind:               full
Repository layout:         manifest
Name mapping:              loaded

Repositories: 11 (10 with names), bundles 3.6 KiB
     KIND  ok  empty  non-existent  missing-data  orphan  total
  project   2      1             0             1       1      5
     wiki   1      2             0             0       0      3
   design   1      0             1             0       0      2
  snippet   1      0             0             0       0      1
```

The [user guide](doc/user-guide.md) walks through common tasks: recovering
one project, migrating repositories to another server, checking backups
regularly, and reading the results.

## What it supports

| | First release |
|---|---|
| Archives | Uncompressed `.tar` backups as written by `gitlab-backup create` |
| GitLab | Recent versions using the manifest repository layout; verified with 19.5 |
| Backups | Full backups with repositories inside the archive |
| Repositories | Projects, wikis, designs, snippets (group wikis mapped); SHA-1 |
| Outputs | Bare mirror repositories or single-file bundles; all refs or branches and tags only |

Incremental backups, server-side repository backups, SHA-256 repositories,
older layouts, compressed or extracted archives, and non-Git data (uploads,
LFS, CI artifacts, the database itself) are detected and reported but not
recovered. See [doc/compatibility.md](doc/compatibility.md).

`glbe` never modifies the backup, never executes SQL, hooks or code from it,
never contacts the network, and never overwrites existing files. See
[SECURITY.md](SECURITY.md).

## Documentation

| Document | Content |
|---|---|
| [doc/user-guide.md](doc/user-guide.md) | Tasks, examples, interpreting results |
| [doc/cli.md](doc/cli.md) | Command reference: selectors, options, JSON output, exit codes |
| [doc/architecture.md](doc/architecture.md) | Backup format, components, name mapping, recovery pipeline |
| [doc/compatibility.md](doc/compatibility.md) | GitLab versions, backup kinds, platforms |
| [doc/development.md](doc/development.md) | Building, testing, CI, releasing |
| [SECURITY.md](SECURITY.md) | Threat model and vulnerability reporting |
| [CONTRIBUTING.md](CONTRIBUTING.md) | How to contribute |
| [CHANGELOG.md](CHANGELOG.md) | Release notes |

## Build from source

```bash
make build          # bin/glbe with version metadata
make test           # unit and integration tests (integration tests need Git)
make gates          # all CI gates: format, tidy, vet, staticcheck, race tests, build, govulncheck
make dist           # cross-compiled binaries and SHA256SUMS in dist/
```

## Versioning and license

Releases follow [Semantic Versioning](https://semver.org/) with tags `vX.Y.Z`.
The command-line flags, exit codes and the JSON `schema_version` are the
public interface; while the version is `0.y.z` they may still change between
minor versions, and every change is listed in the changelog. `glbe version`
prints the version, commit and build date.

License: [MIT](LICENSE).

# User Guide

Document id: `glbe-user-guide-v1`

Status: `active`

Last updated: `2026-11-30`

Practical tasks with `glbe`. The [command reference](cli.md) has every flag;
this guide shows how to use them together.

## Before you start

- You need the backup archive itself: the `*_gitlab_backup.tar` file that
  `gitlab-backup create` (or `gitlab-rake gitlab:backup:create`) wrote. It
  stays untouched; `glbe` only reads it.
- `info`, `list` and `show` need only `glbe`. `extract` and `verify` also need
  Git 2.31 or newer on `PATH`.
- Recovered repositories contain the backed-up source code. Write them to a
  location only you can read; `glbe` creates new directories with mode 0700.
- Plan disk space: each worker needs roughly the size of the bundle it is
  working on twice (the bundle copy and the repository). `extract` and
  `verify` print the total and the largest bundle size before they start.

## 1. Find out what is in a backup

```bash
glbe info backup.tar
```

`info` shows the GitLab version, whether the backup is full or incremental,
whether the database dump could be read (needed for project names), and how
many repositories of each kind are in each state.

```bash
glbe list backup.tar                               # everything
glbe list backup.tar --kind project --state ok     # projects with data
glbe list backup.tar --match 'platform/**'         # one group and its subgroups
glbe list backup.tar --json > inventory.json       # for scripts
```

Patterns: `*` matches within one path level (`platform/*` is
`platform/api` but not `platform/tools/cli`), `**` matches across levels.

To look at one repository closely — refs by type, the HEAD branch, the files
in the archive, and where `extract` would put it:

```bash
glbe show backup.tar --project platform/api
glbe show backup.tar --id 159 --kind wiki
```

## 2. What the states mean

Every repository has a state. It decides what `extract` and `verify` do:

```mermaid
flowchart TB
    s{state}
    s -->|ok| rebuild["rebuild and verify<br/>recovered / verified"]
    s -->|empty| empty{"--include-empty?<br/>(verify: always)"}
    empty -->|yes| create["create an empty repository<br/>with its HEAD branch"]
    empty -->|no| skip1["skipped"]
    s -->|non-existent| skip2["skipped: never created"]
    s -->|orphan| rebuild2["rebuild and verify,<br/>stored under _unmapped/"]
    s -->|"missing-data<br/>invalid"| fail["failed"]
```

| State | Meaning | Typical cause |
|---|---|---|
| `ok` | The repository's data is in the backup | normal |
| `empty` | Backed up as empty (no commits) | new project, unused wiki |
| `non-existent` | GitLab never created this repository | most design repositories |
| `missing-data` | Known, but its data is not in the archive | repository failed to back up, or was skipped |
| `invalid` | Its manifest cannot be read safely | damaged or tampered archive |
| `orphan` | Data without a project in the database | project deleted, or no database dump |

A repository can also be `unsupported` (for example part of an incremental
backup): `glbe` reports it and does not try to rebuild it.

## 3. Recover a project

Preview first; `--dry-run` writes nothing and does not need Git:

```bash
glbe extract backup.tar --project platform/api --with-wiki --output ./recovered --dry-run
glbe extract backup.tar --project platform/api --with-wiki --output ./recovered
```

The result is a bare repository at `./recovered/platform/api.git` (and the
wiki at `platform/api.wiki.git` if it has content). It contains every ref
from the backup, HEAD points at the project's default branch, and Git's
integrity check has passed. Use it like any bare repository:

```bash
git clone ./recovered/platform/api.git api
git -C ./recovered/platform/api.git log --oneline -5
```

Several selectors can be combined; the result is their union:

```bash
glbe extract backup.tar --id 12,15 --project tools/cli --match 'platform/**' --output ./recovered --workers 4
```

Re-running into the same directory never overwrites anything: repositories
that already exist are reported as `failed: destination already exists`,
and the rest continue.

## 4. Move repositories to another Git server

GitLab keeps internal refs (`refs/keep-around/…`, `refs/merge-requests/…`,
`refs/environments/…`) that usually outnumber branches and tags. For a
migration, keep only branches and tags:

```bash
glbe extract backup.tar --match 'platform/**' --refs heads-tags --output ./migrate
cd ./migrate/platform/api.git
git push --mirror https://git.example.com/platform/api.git
```

Or produce one self-contained file per repository:

```bash
glbe extract backup.tar --project platform/api --format bundle --refs heads-tags --output ./bundles
git clone ./bundles/platform/api.bundle api
```

## 5. Check that backups can be restored

`verify` runs the same rebuild and checks as `extract` in a temporary
directory and deletes the result. Empty repositories are checked too.

```bash
glbe verify backup.tar --all --kind all --workers 4
```

Exit code `0` means every repository with data was rebuilt and passed the
checks. In a scheduled job:

```bash
glbe verify "$BACKUP" --all --kind all --workers 4 --json > verify.json
code=$?
if [ "$code" -ne 0 ]; then
  echo "backup verification failed with exit $code" >&2
  jq -r '.results[] | select(.status != "verified" and .status != "skipped") | "\(.name): \(.status) \(.reason)"' verify.json >&2
  exit 1
fi
```

A real 7 GB backup with 634 repositories takes about 80 seconds with four
workers on a laptop.

## 6. Read the results

`extract` and `verify` print one line per repository while they work
(stderr) and a table at the end (stdout):

```text
STATUS     KIND     NAME                   REFS  HEAD    OUTPUT / DETAIL
recovered  project  group/alpha            5     main    group/alpha.git
failed     project  group/gone             -     -       in the database, but not in this backup
recovered  project  group/sub/beta         1     master  group/sub/beta.git
recovered  wiki     group/sub/beta (wiki)  1     main    group/sub/beta.wiki.git

4 repositories: 3 recovered, 1 failed
```

| Exit code | Meaning | What to do |
|---|---|---|
| 0 | Everything selected succeeded (skipped repositories count as success) | — |
| 3 | A selector matched nothing | check names with `glbe list` |
| 4 | Unsupported backup or repositories | see [compatibility](compatibility.md) |
| 5 | Some repositories failed | read the `DETAIL` column; the others are complete |
| 130 | Interrupted | completed repositories are kept; rerun into a new directory, or delete the partial set first |

`HEAD` can show `(unborn)` for an empty repository, or `(dangling)` when the
default branch is not among the written refs (for example after
`--refs heads-tags` on an unusual setup); a warning explains it.

## 7. Without the database dump

If the dump is missing or unreadable, `info` says so and names are not
available. Repositories are still listed by disk path, and they can be
recovered by disk path or all at once:

```bash
glbe list backup.tar --kind project
glbe extract backup.tar --disk-path '@hashed/4e/07/4e07408562bedb8b60ce05c1decfe3ad16b72230967de01f640b7e4729b49fce' --output ./recovered
glbe extract backup.tar --all --output ./recovered       # stored under _unmapped/<storage>/<disk path>.git
```

For a project whose numeric ID you know, the hashed path is the SHA-256 of
the ID: `printf %s 159 | sha256sum`.

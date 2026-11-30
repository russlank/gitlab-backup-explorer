# Architecture

Document id: `glbe-architecture-v1`

Status: `draft`

Last updated: `2026-11-30`

## Goals and non-goals

`glbe` reads a GitLab backup archive in place and recovers Git repositories
from it. It is not a GitLab restore tool: users, issues, merge requests, CI
data, registry, uploads and LFS objects are out of scope for the first
release, as are incremental backups and backups whose repositories were
written to external object storage.

## The GitLab backup format (manifest layout)

Observed in GitLab 19.x full backups; earlier releases use other layouts.

```text
backup_information.yml                                   metadata (Ruby-tagged YAML)
db/database.sql.gz                                       pg_dump, plain SQL
repositories/backup_ids/<backup-id>                      empty marker file
repositories/manifests/<storage>/<disk_path>.git/<backup-id>.toml
repositories/<storage>/<disk_path>.git/<backup-id>/001.bundle
repositories/<storage>/<disk_path>.git/<backup-id>/001.refs
uploads.tar.gz, artifacts.tar.gz, registry.tar.gz, …     other components (ignored)
```

**`backup_information.yml`** uses Ruby symbol keys (`:gitlab_version:`) and
Ruby object tags (`!ruby/object:ActiveSupport::TimeWithZone`). The decoder
treats unknown tags as plain data and never instantiates objects. Relevant
keys: `backup_id`, `gitlab_version`, `full_backup_id` (empty for full
backups), `skipped`, `repositories_server_side`.

**Manifest** (one TOML file per repository):

```toml
empty = false
non_existent = false
object_format = 'sha1'
head_reference = 'refs/heads/main'

[[steps]]
bundle_path = 'default/@hashed/…/<id>/001.bundle'
ref_path = 'default/@hashed/…/<id>/001.refs'
custom_hooks_path = 'default/@hashed/…/<id>/001.custom_hooks.tar'
```

Paths are relative to `repositories/`. Observed states:

| Manifest | Files in the archive |
|---|---|
| `empty = false`, `object_format = 'sha1'` | bundle and refs |
| `empty = true`, `non_existent = false` | 0-byte refs file, no bundle |
| `empty = true`, `non_existent = true`, `object_format = ''` | nothing |

`custom_hooks_path` is always present but the file usually is not; a missing
hooks file is normal.

**Refs file**: one `<oid> <refname>` per line; the line for `HEAD` holds the
resolved commit, while the symbolic HEAD target comes from `head_reference`.
GitLab-internal namespaces (`refs/keep-around`, `refs/merge-requests`,
`refs/environments`, `refs/tmp`) usually outnumber branches and tags.

**Repository kinds and names.** Projects live at
`@hashed/xx/yy/<sha256(project id)>`, wikis and designs at the same path with
`.wiki` / `.design`, snippets at `@snippets/xx/yy/<sha256(snippet id)>`, group
wikis under `@groups/`. A project and a snippet with the same numeric ID
share the hash, so identity is always `(storage, disk path)`. Names come from
these tables in the dump: `project_repositories`, `snippet_repositories`,
`group_wiki_repositories`, `project_wiki_repositories`,
`design_management_repositories`, `routes` (full path) and `shards` (storage
name).

## Components

```text
cmd/glbe/          process wiring only
internal/cli/      flags, human/JSON rendering, exit codes
internal/buildinfo version, commit, build date
internal/archive/  TAR index, safe member paths, section readers
internal/backup/   metadata, layout detection, manifests, refs files
internal/catalog/  streaming COPY decoder and name mapping
internal/inventory/ archive + manifests + catalog joined; selectors; output names
internal/testfixture/ synthetic backup builder for tests
internal/recovery/ plan, output paths, staging, Git steps, verification, publication, workers
internal/gitexec/  the only package that runs git
```

Dependencies point downwards (`cli` → `inventory` → `catalog`/`backup` →
`archive`; later `cli` → `recovery` → `inventory`, `gitexec`). The only
third-party dependency is a TOML decoder (`github.com/BurntSushi/toml`);
`backup_information.yml` and the SQL dump use small dedicated parsers. Interfaces are introduced only where a
second implementation is planned.

## Key design decisions

1. **Read the archive in place.** One pass over the TAR headers builds an
   index of member offsets; bodies are skipped by seeking, so indexing a
   multi-gigabyte archive reads only headers (a 7 GB backup with about 3,800
   entries: about 5 MB read, 15 ms). Members are then read with
   `io.SectionReader`, concurrently.
2. **Parse the dump, never execute it.** Only `COPY … FROM stdin` blocks of
   the needed tables are decoded, columns are mapped by name from the COPY
   header, and other tables are skipped without retaining data.
3. **Native Git for object handling.** Bundles are imported with
   `git bundle verify` / `git bundle unbundle`, refs written in one
   `git update-ref --stdin` transaction, HEAD set with `git symbolic-ref`, and
   the result checked with `git fsck --full --strict`. Git runs without a
   shell, with an environment built from scratch (no inherited `GIT_*`
   variables, `HOME` pointing to the temporary directory, system and global
   configuration off), hooks, templates, fsmonitor, credential helpers and all
   transports disabled, bounded output, and in its own process group so that
   cancellation also stops helpers such as `index-pack`.
4. **Verify before publishing.** Every repository is built in a staging
   directory on the output filesystem and renamed into place only after its
   refs equal the backed-up refs and `fsck` passes. Existing destinations are
   never overwritten; interrupted runs leave nothing behind.
5. **Fail closed.** Unknown layouts, incremental chains, server-side backups,
   SHA-256 repositories and ambiguous selections are reported, not guessed.
6. **Detect by evidence, not version.** The GitLab version is reported, but
   the layout is detected from the files present.

## Name mapping

Project rows (`project_repositories`) give storage, disk path and project ID;
`routes` (`source_type = 'Project'`) gives the full path. Wikis and designs
use the project's disk path plus `.wiki` / `.design`. Snippets come from
`snippet_repositories`, group wikis from `group_wiki_repositories` with the
group's route. A disk path claimed twice stays unmapped. Archive repositories
with data but no database row are `orphan`; projects, snippets and group
wikis in the database without archive data are `missing-data` (missing wikis
and designs are normal: they were never created).

## Recovery pipeline (per repository)

1. Plan: require `object_format = 'sha1'`, exactly one step, and the bundle and
   refs members present in the index.
2. Stage: `git init --bare --object-format=sha1` in `DIR/.glbe-staging-<random>/`.
3. Import: copy the bundle member to staging, `git bundle verify`,
   `git bundle unbundle`, remove the copy.
4. Refs: validate OIDs and ref names, apply the `--refs` filter, apply with
   one `git update-ref --stdin` transaction, set HEAD from `head_reference`
   (reported as dangling if the target is absent).
5. Verify: refs equal the expected set; `git fsck --full --strict` passes;
   the refs file's `HEAD` commit equals the resolved HEAD.
6. Publish: rename into place (refuse if the destination exists). For
   `--format bundle`, `git bundle create --all`, verified in a fresh
   repository, then renamed into place.
7. Clean up staging on success, failure and interruption.

Temporary disk use per worker is roughly the bundle size plus the repository
size. Ref names from the refs file and the manifest HEAD are validated with
Git's ref-name rules before use.

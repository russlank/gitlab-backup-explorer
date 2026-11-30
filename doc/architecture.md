# Architecture

Document id: `glbe-architecture-v2`

Status: `active`

Last updated: `2026-11-30`

How `glbe` reads a GitLab backup and rebuilds repositories, and why it is
built this way. For usage see the [user guide](user-guide.md) and the
[command reference](cli.md).

## Goals and non-goals

`glbe` reads a GitLab backup archive in place and recovers Git repositories
from it. It is not a GitLab restore tool: users, issues, merge requests, CI
data, the container registry, uploads and LFS objects are out of scope, as
are (for now) incremental backups and backups whose repositories were written
to external object storage.

## The GitLab backup format (manifest layout)

Observed in GitLab 19.x full backups; earlier releases use other layouts.

```text
backup_information.yml                                   metadata (Ruby-tagged YAML)
db/database.sql.gz                                       pg_dump, plain SQL
repositories/backup_ids/<backup-id>                      empty marker file
repositories/manifests/<storage>/<disk_path>.git/<backup-id>.toml
repositories/<storage>/<disk_path>.git/<backup-id>/001.bundle
repositories/<storage>/<disk_path>.git/<backup-id>/001.refs
uploads.tar.gz, artifacts.tar.gz, registry.tar.gz, …     other components (reported, not read)
```

**`backup_information.yml`** uses Ruby symbol keys (`:gitlab_version:`) and
Ruby object tags (`!ruby/object:ActiveSupport::TimeWithZone`). `glbe` reads
the flat top-level mapping with a small dedicated parser that never
instantiates tagged objects; a tagged value is replaced by its nested `utc`
(or `time`) field. Relevant keys: `backup_id`, `gitlab_version`,
`full_backup_id` (empty for full backups), `skipped`,
`repositories_server_side`.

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

Paths are relative to `repositories/`. Observed combinations:

| Manifest | Files in the archive | `glbe` state |
|---|---|---|
| `empty = false`, `object_format = 'sha1'` | bundle and refs | `ok` |
| `empty = true`, `non_existent = false` | 0-byte refs file, no bundle | `empty` |
| `empty = true`, `non_existent = true`, `object_format = ''` | nothing | `non-existent` |

`custom_hooks_path` is always present but the file usually is not; a missing
hooks file is normal. Hook archives are never extracted. More than one step
means an incremental chain (reported as unsupported). Unknown manifest keys
are reported per repository.

**Refs file**: one `<oid> <refname>` per line. The `HEAD` line holds the
resolved commit; the symbolic HEAD target comes from `head_reference`.
GitLab-internal namespaces (`refs/keep-around`, `refs/merge-requests`,
`refs/environments`, `refs/tmp`) usually outnumber branches and tags.

**Repository kinds.** Projects live at `@hashed/xx/yy/<sha256(project id)>`,
wikis and designs at the same path with `.wiki` / `.design`, snippets at
`@snippets/xx/yy/<sha256(snippet id)>`, group wikis under `@groups/`, object
pools under `@pools/`. A project and a snippet with the same numeric ID share
the hash, so a repository's identity is always `(storage, disk path)`.

## Components

```mermaid
flowchart TB
    main["cmd/glbe<br/>signals, process exit"] --> cli["internal/cli<br/>flags, output, exit codes"]
    cli --> recovery["internal/recovery<br/>plan, output paths, staging,<br/>verification, publication, workers"]
    cli --> inventory["internal/inventory<br/>repositories with names,<br/>selectors, output names"]
    recovery --> inventory
    recovery --> gitexec["internal/gitexec<br/>the only place that runs git"]
    inventory --> backup["internal/backup<br/>metadata, layout, manifests,<br/>refs files, states"]
    inventory --> catalog["internal/catalog<br/>COPY decoder,<br/>name mapping"]
    backup --> archive["internal/archive<br/>in-place TAR index"]
    inventory --> archive
```

`internal/buildinfo` (version identity) and `internal/testfixture` (synthetic
backups for tests) sit beside these. Dependencies only point downwards, and
there is no public Go API. The only third-party dependency is a TOML decoder
(`github.com/BurntSushi/toml`); `backup_information.yml` and the SQL dump use
small dedicated parsers. Interfaces exist only where there is a second
implementation (`archive.Source`: a file or an in-memory reader).

## Key design decisions

1. **Read the archive in place.** One pass over the TAR headers builds an
   index of member offsets; bodies are skipped by seeking, so indexing a
   multi-gigabyte archive reads only headers (a 7 GB backup with about 3,800
   entries: about 5 MB read in 15 ms). Members are then read concurrently
   through `io.SectionReader`. Names are validated: absolute paths, `..`,
   NUL bytes, backslashes, non-canonical paths and duplicates are rejected,
   and links, devices and sparse entries are never read.
2. **Parse the dump, never execute it.** The gzip stream is decoded on the
   fly; only the `COPY … FROM stdin` blocks of the needed tables are decoded,
   columns are mapped by name from each COPY header, rows are bounded in
   size, and other tables are discarded without being kept.
3. **Native Git for object handling.** Bundles are imported with
   `git bundle verify` / `git bundle unbundle`, refs written in one
   `git update-ref --stdin` transaction, HEAD set with `git symbolic-ref`, and
   the result checked with `git fsck --full --strict`. Git runs without a
   shell, with an environment built from scratch (no inherited `GIT_*`
   variables, `HOME` pointing to the temporary directory, system and global
   configuration off); hooks, templates, fsmonitor, credential helpers and all
   transports are disabled; output is bounded; and on Unix-like systems each command runs in its own
   process group so cancellation also stops helpers such as `index-pack`
   (on Windows Git itself is stopped and helpers get a short grace period).
4. **Verify before publishing.** Every repository is built in a staging
   directory on the output filesystem and renamed into place only after its
   refs equal the backed-up refs and `fsck` passes. Existing destinations are
   never overwritten, and staging is removed on success, failure and
   interruption.
5. **Fail closed.** Unknown layouts, incremental chains, server-side backups,
   SHA-256 repositories, unsafe paths and ambiguous selections are reported,
   not guessed.
6. **Detect by evidence, not version.** The GitLab version is reported, but
   the layout is detected from the files present.

## Name mapping

```mermaid
flowchart LR
    pr["project_repositories<br/>shard_id, disk_path, project_id"] --> proj["project<br/>disk_path"]
    pr -.->|"+ .wiki"| wiki["wiki<br/>disk_path.wiki"]
    pr -.->|"+ .design"| design["design<br/>disk_path.design"]
    routes["routes<br/>source_type, source_id, path"] -->|"Project → full path"| proj
    sr["snippet_repositories<br/>shard_id, snippet_id, disk_path"] --> snip["snippet"]
    gw["group_wiki_repositories<br/>shard_id, group_id, disk_path"] --> gwiki["group wiki"]
    routes -->|"Namespace → full path"| gwiki
    shards["shards<br/>id, name"] -->|storage name| proj
```

Projects come from `project_repositories` (storage, disk path, project ID)
and `routes` with `source_type = 'Project'` (full path); wikis and designs
use the project's disk path plus `.wiki` / `.design`. Snippets come from
`snippet_repositories`, group wikis from `group_wiki_repositories` and the
group's `Namespace` route. `shards` names the storage. These are the only
tables read.

The catalog is joined with the repositories found in the archive by
`(storage, disk path)`:

- a disk path claimed by two rows stays unmapped (reported);
- data in the archive without a database row is `orphan`;
- projects, snippets and group wikis in the database without data in the
  archive are `missing-data` (missing wikis and designs are normal: they
  were never created);
- without a readable dump, everything is listed by disk path.

## Recovery pipeline

Each selected repository goes through the same steps, in one of a bounded
number of workers. `verify` stages in the system temporary directory and
discards the result; `extract` stages inside `--output` so the final rename
stays on one filesystem.

```mermaid
flowchart TB
    plan["plan: state, support,<br/>destination checks"] -->|"never created,<br/>empty without --include-empty"| skipped([skipped])
    plan -->|"missing data, unsafe or<br/>colliding destination"| failed([failed])
    plan -->|"incremental, SHA-256"| unsupported([unsupported])
    plan --> stage["stage: git init --bare<br/>--template= --object-format=sha1"]
    stage --> import["import: copy bundle,<br/>git bundle verify, unbundle"]
    import --> refs["refs: validate names,<br/>apply --refs filter,<br/>one update-ref transaction"]
    refs --> head["HEAD: symbolic-ref<br/>from the manifest"]
    head --> check["verify: refs equal the refs file,<br/>git fsck --full --strict"]
    check -->|"--format bundle"| bundle["git bundle create --all,<br/>verify in a fresh repository"]
    check --> publish["publish: rename into place<br/>(never over an existing path)"]
    bundle --> publish
    publish --> done([recovered / verified])
    import -->|error| failed
    refs -->|error| failed
    head -->|error| failed
    check -->|error| failed
    bundle -->|error| failed
```

Staging is removed in every case, including interruption. With
`--format bundle`, empty repositories are skipped because a bundle cannot be
empty.

One repository during `extract`:

```mermaid
sequenceDiagram
    participant W as worker
    participant A as archive index
    participant G as git (sandboxed)
    participant F as output directory
    W->>F: create .glbe-staging-*/
    W->>G: init --bare (staging/repo.git)
    W->>A: read bundle member (offset, size)
    A-->>W: bytes
    W->>F: write staging/in.bundle
    W->>G: bundle verify, bundle unbundle
    W->>A: read refs file
    W->>G: update-ref --stdin (all refs, one transaction)
    W->>G: symbolic-ref HEAD refs/heads/…
    W->>G: for-each-ref, fsck --full --strict
    G-->>W: refs listing, exit 0
    W->>F: rename staging/repo.git to the output path
    W->>F: remove staging
```

Checks and their outcome:

| Check | On failure |
|---|---|
| bundle verifies against an empty repository | repository fails |
| ref names valid (Git's ref-name rules) | repository fails |
| refs after import equal the refs file (after filtering) | repository fails |
| `git fsck --full --strict` | repository fails |
| HEAD branch among the written refs | `dangling`, with a warning |
| refs file `HEAD` commit equals the resolved HEAD | warning |
| new bundle verifies in a fresh repository, refs equal | repository fails |

Temporary disk use per worker is roughly the bundle size plus the size of
the rebuilt repository. Output paths are derived from the project path; a
path segment that is unsafe (`..`, a reserved device name such as `CON`,
control or forbidden characters, a trailing dot or space) makes `glbe` use
`_unmapped/<storage>/<disk path>.git` instead, and two repositories mapping
to the same path (also case-insensitively, or one inside the other) both
fail. Directories created by `glbe` have mode 0700.

Results are kept in input order, so output is identical for any number of
workers. Repositories finished before an interruption remain published and
are complete; the interrupted ones leave nothing behind.

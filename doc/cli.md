# CLI Contract

Document id: `glbe-cli-v1`

Status: `draft` — describes the first release; commands marked *planned* are not implemented yet.

Last updated: `2026-11-30`

## Commands

| Command | State | Purpose |
|---|---|---|
| `glbe version [--json]` | implemented | Version, commit, build date, Go version, platform |
| `glbe help` | implemented | Command list |
| `glbe info BACKUP.tar [--json]` | implemented | Backup ID, GitLab version, creation time, full/incremental, server-side flag, skipped components, storages, repository counts by kind and state, non-Git components, warnings |
| `glbe list BACKUP.tar [filters] [--json]` | implemented | All repositories: full path, kind, ID, storage, state, bundle size, ref count, HEAD |
| `glbe show BACKUP.tar SELECTOR [--json]` | implemented | One repository: manifest values, artifacts with sizes, refs by namespace, name-mapping evidence, extraction plan |
| `glbe extract BACKUP.tar SELECTOR... --output DIR` | planned | Rebuild and publish verified repositories |
| `glbe verify BACKUP.tar SELECTOR...` | planned | Same pipeline as `extract` in a temporary directory; publishes nothing |

## Selectors

| Selector | Meaning |
|---|---|
| `--project group/sub/name` | Exact full path, case-sensitive |
| `--id N` | Project ID; `--snippet-id N` for snippets |
| `--disk-path @hashed/ab/cd/<hash>[.wiki]` | Exact disk path; works without the database dump |
| `--match GLOB` | Glob on full path: `*` does not cross `/`, `**` does |
| `--all` | Every repository of the selected `--kind` |

`--kind project|wiki|design|snippet|group_wiki|pool|unknown|all` narrows
selection (default `project` for `show`, `extract` and `verify`; `all` for
`list`; a `--disk-path` or `--snippet-id` implies its own kind). `--storage`
qualifies `--disk-path`. `list` also accepts `--state` (comma-separated or
repeated). Flags may come before or after the archive path. Selectors can be
repeated in `extract` and `verify`. No match → exit 3; `show` with several
matches → exit 3 with the candidates listed. Without a readable database dump
only `--disk-path` and `--all` work.

## `extract` options

| Option | Default | Meaning |
|---|---|---|
| `--output DIR` | required | Destination root; must not contain the target paths already |
| `--format mirror\|bundle` | `mirror` | Bare repository `<path>.git`, or a single bundle `<path>.bundle` rebuilt from the verified mirror |
| `--refs all\|heads-tags` | `all` | `heads-tags` drops GitLab-internal refs (`refs/keep-around`, `refs/merge-requests`, `refs/environments`, `refs/tmp`, …), suitable for pushing elsewhere |
| `--with-wiki` | off | Also extract each selected project's wiki when it has content |
| `--include-empty` | off | Create empty repositories (with the recorded HEAD) instead of skipping them |
| `--dry-run` | off | Resolve selection, check artifacts and destination, print the plan; no Git, no writes |
| `--workers N` | 1 | Repositories processed in parallel |
| `--json` | off | JSON result document on stdout |

Output layout: `DIR/<full/path>.git`, wikis `<full/path>.wiki.git`, designs
`<full/path>.design.git`, snippets `snippets/<id>.git`, unmapped repositories
`_unmapped/<storage>/<disk_path>.git`.

## Repository states

| State | Meaning |
|---|---|
| `ok` | Repository data present |
| `empty` | Backed up as empty (no bundle); skipped unless `--include-empty` |
| `non-existent` | GitLab recorded the repository as never created; never extracted |
| `missing-data` | Known from the database dump, or listed in a manifest, but the data is not in the archive |
| `invalid` | Manifest unreadable or with unsafe paths; never extracted |
| `orphan` | Data in the archive without a database entry; selectable by `--disk-path` |

A repository can also carry an `unsupported` reason (incremental chain,
SHA-256 object format); `show` reports it and extraction refuses it.

## Output

Progress and warnings go to stderr. `--json` writes one document to stdout:

```json
{"schema_version": 1, "backup": {}, "results": [], "warnings": [], "summary": {}}
```

Results are sorted by kind, full path and disk path, independent of worker
order. `schema_version` changes only on incompatible changes.

| Command | `results` | `summary` |
|---|---|---|
| `info` | `[]` | counts: `total`, `mapped`, `bundle_bytes`, `by_kind`, `by_state`, `by_kind_and_state` |
| `list` | one object per repository: `name`, `kind`, `state`, `full_path`, `project_id`/`snippet_id`/`group_id`, `storage`, `disk_path`, `bundle_size`, `ref_count`, `head`, `output_path`, `mapping`, `in_archive`, `unsupported`, `issues` | counts of the listed repositories |
| `show` | one object: the `list` fields plus `manifest_path`, `manifest`, `artifacts`, `refs_by_namespace`, `head_oid`, `extract` | `{"matched": 1}` |

`backup` holds `path`, `size`, `backup_id`, `gitlab_version`, `created_at`,
`installation_type`, `layout`, `incremental`, `repositories_server_side`,
`skipped`, `storages`, `catalog` (`loaded`, `missing`, `failed`) and
`components`.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Everything requested succeeded |
| 1 | Runtime error (I/O, Git missing, corrupt archive, internal) |
| 2 | Usage error |
| 3 | Selection matched nothing, or was ambiguous where one match was required |
| 4 | Unsupported input (incremental backup, server-side repository backup, SHA-256 repository, unknown or older layout, extracted directory) |
| 5 | Some or all selected repositories failed recovery or verification |
| 130 | Interrupted (Ctrl-C / SIGTERM) |

# Changelog

All notable changes are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2026-12-01

First release: explore and recover Git repositories from full GitLab backups
(manifest repository layout) without GitLab.

### Added

- `glbe info`: backup metadata, layout, name-mapping status, repository
  counts by kind and state, other components.
- `glbe list`: repositories with names, kinds, states, IDs, disk paths,
  bundle sizes, ref counts and HEAD; filters by kind, state, glob, project,
  ID, snippet ID, disk path and storage.
- `glbe show`: one repository with its manifest, archive files, refs by
  namespace, HEAD commit and extraction target.
- `glbe extract`: rebuilds repositories as verified bare mirrors or bundles
  (`--format`), with `--refs heads-tags`, `--with-wiki`, `--include-empty`,
  `--dry-run`, `--workers` and repeatable selectors; never overwrites.
- `glbe verify`: the same pipeline in a temporary directory, including empty
  repositories.
- Versioned JSON output (`schema_version` 1) with deterministic order for
  every command; documented exit codes.
- Project names from the database dump: projects, wikis, designs, snippets
  and group wikis; orphaned and missing repositories reported.
- Binaries for Linux (amd64, arm64), macOS (amd64, arm64) and Windows
  (amd64) with `SHA256SUMS`.

### Security

- Hostile archive entries rejected; manifest paths confined to archive
  members; the dump parsed, never executed; Ruby tags never instantiated.
- Git sandboxed: no shell, environment built from scratch, no hooks,
  templates, credential helpers or transports, process-group cancellation.
- Unsafe output names replaced by the disk-path location; collisions fail;
  no writes outside `--output`.
- Fuzz targets for all parsers of untrusted input, run weekly in CI.

### Known limitations

- Incremental backups, server-side repository backups, SHA-256 repositories,
  older (legacy, pointer) layouts, compressed or extracted archives are
  detected and refused.
- Only Git repositories are recovered; uploads, LFS objects, CI data and the
  database are not.
- Verified against one GitLab-produced backup (19.5.8); other recent versions
  are expected to work but untested.

[Unreleased]: https://github.com/russlank/gitlab-backup-explorer/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/russlank/gitlab-backup-explorer/releases/tag/v0.1.0

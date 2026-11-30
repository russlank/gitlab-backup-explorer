# Changelog

All notable changes are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- `glbe extract`: rebuilds selected repositories as verified bare mirrors or
  bundles (`--format`), with `--refs heads-tags`, `--with-wiki`,
  `--include-empty`, `--dry-run`, `--workers` and repeatable selectors;
  staging plus rename publication, never overwriting; unsafe names fall back
  to the disk path; colliding destinations fail.
- `glbe verify`: the same pipeline in a temporary directory, including empty
  repositories.
- Sandboxed Git runner: no shell, environment built from scratch, no
  hooks/templates/transports, bounded output, process-group cancellation.
- `glbe info`: backup metadata, layout, name-mapping status, repository counts
  by kind and state, other components.
- `glbe list`: repositories with names, kinds, states, IDs, disk paths, bundle
  sizes, ref counts and HEAD; filters `--kind`, `--state`, `--match`,
  `--project`, `--id`, `--snippet-id`, `--disk-path`, `--storage`.
- `glbe show`: one repository with manifest, artifacts, refs by namespace and
  the planned extraction target.
- `--json` for all three, with a versioned envelope and deterministic order.
- In-place TAR index (bodies skipped by seeking), Ruby-tagged metadata parser,
  manifest parser, streaming PostgreSQL COPY decoder; hostile archive entries
  are rejected; fuzz tests for all parsers.
- MIT license.
- Project skeleton: `glbe version` (text and `--json`), `glbe help`, documented
  exit codes.
- Quality gates script shared by Make, GitHub Actions and Woodpecker CI;
  cross-compiled release binaries with `SHA256SUMS`.
- Documentation: CLI contract, architecture and backup format, compatibility,
  development guide, security policy.

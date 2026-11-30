# Changelog

All notable changes are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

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

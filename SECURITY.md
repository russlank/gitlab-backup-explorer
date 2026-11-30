# Security

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub's
**Security → Report a vulnerability** form on this repository, not in public
issues. Include the `glbe version` output and, if possible, a minimal
synthetic archive that reproduces the problem. Never attach a real backup.

## Threat model

`glbe` processes backup archives that may be damaged or crafted, and it runs
Git on their content. It treats every input as hostile.

| Area | Protection |
|---|---|
| Archive entries | Absolute paths, `..`, NUL bytes, backslashes, non-canonical names and duplicate entries are rejected and reported; links, devices and sparse entries are indexed but never read. Entry count and metadata sizes are bounded. |
| Manifest paths | Must be canonical paths of archive members under `repositories/`; they never refer to the filesystem. |
| Database dump | Parsed, never executed. Only the `COPY` data of five mapping tables is decoded; rows are bounded in size; other data is discarded. |
| Metadata | Ruby object tags in `backup_information.yml` are never instantiated. |
| Output paths | Project paths from the dump are untrusted: a path with an unsafe segment (`..`, reserved device names, control or forbidden characters) is replaced by the storage/disk-path location; collisions (also case-insensitive) fail; nothing is written outside `--output`; existing paths are never overwritten. |
| Git | Started without a shell, with fixed arguments and an environment built from scratch (no inherited `GIT_*` variables, no user or system configuration, `HOME` set to the temporary directory). Hooks, templates, fsmonitor, credential helpers and every transport are disabled; ref names are validated before use; output is bounded; canceling stops Git (on Unix-like systems the whole process group, including helpers). |
| Custom hooks | Hook archives in the backup are never extracted or run. |
| Resources | Bundles and dumps are streamed; parallelism is bounded by `--workers`; staging is removed on failure and interruption. |

Parsers of untrusted input (TAR index, metadata, manifests, refs files, COPY
data) have Go fuzz targets that run weekly in CI.

## Privacy

Recovered repositories, JSON output and progress messages contain repository
names and paths from the backup, and recovered repositories contain its
source code. Directories created by `glbe` (including `--output` when it does
not exist) have mode 0700; files inside repositories follow Git and your
umask. Choose an output location that only you can read. `glbe` sends no
telemetry and makes no network connections.

# Compatibility

Document id: `glbe-compatibility-v2`

Status: `active`

Last updated: `2026-11-30`

`glbe` detects the backup layout from the files in the archive; the GitLab
version is reported but does not gate behavior.

| GitLab backup | Layout | Status |
|---|---|---|
| 19.5 full, repositories in the archive | manifest | Verified: automated opt-in tests against a real 19.5.8 backup (not distributed) — all commands; `verify` of all 634 repositories (477 rebuilt and checked, 157 never created) in about 80 s with 4 workers |
| ~16.x–19.x full, repositories in the archive | manifest | Expected to work; needs fixtures |
| Any incremental backup | manifest | Detected and refused (exit 4) |
| `repositories_server_side: true` | — | Detected and refused (exit 4) |
| Older releases | legacy, pointer | Detected and reported; `list` exits 4; recovery not supported yet |
| SHA-256 repositories | — | Detected and refused (exit 4) |
| Compressed (`.tar.gz`) or extracted archives | — | Not supported yet |

Status terms: **Verified** — an automated test passes against a backup that
GitLab itself produced for that version. **Expected** — same format, not yet
tested. Nothing is marked Verified until such a test exists.

Status terms are about GitLab-produced backups; synthetic test archives
cover each layout feature and hostile inputs on every platform, but do not
make a version "Verified".

## Platforms

| Platform | Binaries | Tested in CI |
|---|---|---|
| Linux amd64 | yes | all gates, race detector, release build |
| Linux arm64 | yes | builds |
| macOS amd64, arm64 | yes | unit and integration tests (arm64 runner) |
| Windows amd64 | yes | unit and integration tests |

## Requirements

- Git 2.31 or newer on `PATH` for `extract` and `verify` (tested with 2.43
  locally; CI runners use their current Git). `info`, `list`, `show` and
  `extract --dry-run` do not need Git.
- Free disk space: per worker about the size of the bundle being processed
  plus the rebuilt repository, plus the final output for `extract`.

# Compatibility

Document id: `glbe-compatibility-v1`

Status: `draft`

Last updated: `2026-11-30`

`glbe` detects the backup layout from the files in the archive; the GitLab
version is reported but does not gate behavior.

| GitLab backup | Layout | Status |
|---|---|---|
| 19.5 full, repositories in the archive | manifest | `info`/`list`/`show` verified by an automated opt-in test against a real 19.5.8 backup (not distributed); recovery in progress |
| ~16.x–19.x full, repositories in the archive | manifest | Expected to work; needs fixtures |
| Any incremental backup | manifest | Detected and refused (exit 4) |
| `repositories_server_side: true` | — | Detected and refused (exit 4) |
| Older releases | legacy, pointer | Detected and reported; `list` exits 4; recovery not supported yet |
| SHA-256 repositories | — | Detected and refused (exit 4) |
| Compressed (`.tar.gz`) or extracted archives | — | Not supported yet |

Status terms: **Verified** — an automated test passes against a backup that
GitLab itself produced for that version. **Expected** — same format, not yet
tested. Nothing is marked Verified until such a test exists.

Requirements: Git 2.43 or newer for `extract` and `verify` (the minimum will
be confirmed by CI). `info`, `list` and `show` do not need Git.

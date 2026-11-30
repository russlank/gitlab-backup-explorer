# Security

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub's
**Security → Report a vulnerability** form on this repository, not in public
issues. Include the `glbe version` output and, if possible, a minimal
synthetic archive that reproduces the problem. Never attach a real backup.

## Threat model (summary)

`glbe` processes backup archives that may be corrupted or crafted. It treats
every input as hostile:

- **Archive paths**: absolute paths, `..`, NUL bytes, duplicates, links and
  device entries are rejected; manifest paths must resolve to archive members
  under `repositories/`, never to the filesystem.
- **Output paths**: names from the database dump are sanitized per segment
  and must stay under `--output`; colliding destinations (including
  case-insensitive collisions) fail instead of overwriting.
- **No code execution from the backup**: SQL is parsed, never executed; YAML
  object tags are not instantiated; custom hooks are not extracted or run;
  Git runs without a shell, hooks, system/global configuration, credential
  prompts or network transports.
- **Resources**: bundles and dumps are streamed, not loaded into memory;
  parallelism is bounded by `--workers`.
- **Privacy**: recovered repositories and reports may contain private data;
  files are created with owner-only permissions. Logs and JSON contain
  repository names and paths but no database rows beyond the name mapping.

Parsers of untrusted input (TAR headers, COPY data, TOML manifests, refs
files) are covered by Go fuzz tests.

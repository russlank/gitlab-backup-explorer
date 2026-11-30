# Contributing

Thanks for your interest. Until the first release the design is still moving;
please open an issue before starting larger work.

1. Read [doc/development.md](doc/development.md) and
   [doc/architecture.md](doc/architecture.md).
2. Keep changes small and focused; one behavior per pull request.
3. Add tests for new behavior, including error paths. Parsers of untrusted
   input get fuzz tests.
4. Update [doc/cli.md](doc/cli.md) or [doc/architecture.md](doc/architecture.md)
   in the same pull request when behavior changes, and add a line to the
   *Unreleased* section of [CHANGELOG.md](CHANGELOG.md).
5. Run `make gates` before pushing.
6. Never include real GitLab backups, dumps, or data derived from them in
   issues, tests or pull requests.

Commit messages: imperative subject line of at most 72 characters, a blank
line, then what changed and why.

# Changelog

All notable changes to git-everref are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project
adheres to [Semantic Versioning](https://semver.org/).

The project is under development and has not been released yet; the first
published version will be **1.0.0**.

## [Unreleased]

### Added
- The core engine: `add`, `rm`, `list`, `run`, `status`, `log`, and
  `reset`, with git-style conventions throughout (current-branch default,
  `-C`/`-c`/`--dry-run`/`-q`/`-v`, `--porcelain`, stable exit codes
  0/1/2). Protected refs are copied to backup remotes as an append-only
  event log — only ref creations and fast-forwards, never a delete or a
  force-update — with a per-ref journal recording every observed tip, so
  the refs active at any past moment can be reconstructed.
- Bridge mode: a branch or tag of a remote this clone fetches from can be
  protected (`origin/main`), refreshed from its source before every backup.
  An unreachable source is an error, never a deletion, and the source
  remote is strictly read-only.
- `restore` and `restore --at <time>`: rebuild the active refs — or the
  state at any past moment, replayed from the journal — from one or
  several backup remotes, reconciled by containment. Restore never
  overwrites an existing ref and never pushes anywhere.
- Triggers and schedules, reconciled declaratively from git config on
  every invocation: `post-commit` and `pre-push` hooks for local branches;
  `reference-transaction` (git ≥ 2.28) backing a bridged branch up the
  moment a fetch records a new upstream tip; and per-branch systemd user
  timers via `--schedule`. Hook blocks coexist with existing hooks,
  detach their runs so git commands return at once, survive `set -u`
  wrappers, and can never recurse; timers remove themselves when their
  repository or cadence disappears.
- Tag backup per backup remote (`tags` command) under the same
  append-only discipline: a moved tag always starts a new lineage, a
  deleted tag gets a tombstone.
- `expire`: prune local everref state under strict safety rules — it acts
  only on local refs, never on a backup remote.
- Man pages and shell completions.
- Release automation: pushing a `v*` tag runs the full test suite and
  publishes prebuilt binaries (Linux/macOS, amd64/arm64, with man pages
  and checksums) to the GitHub releases page via GoReleaser.
- The test suite: unit tests for all pure logic, plus an end-to-end
  integration suite of nine feature-scoped bash suites that drive the
  real binary against real git repositories and verify the append-only
  invariant directly (`shellcheck`/`shfmt` clean, fully isolated
  filesystem footprint documented by `run.sh --help`). CI runs the full
  suite on Linux and macOS, and a release publishes only after both
  pass against the tagged tree.

# Changelog

All notable changes to everref are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project
adheres to [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Changed
- Module renamed to `github.com/daojyun/git-everref` and the binary to
  `git-everref` — the name git itself looks for, so `git everref` works
  the moment the binary is on `PATH`, including straight from
  `go install`. `make install` now links the `everref` alias the other
  way around. The design document's §1 wording is corrected accordingly
  (git discovers subcommands by the `git-` prefix, not by plain name).

### Changed
- The README Install section now labels each installation approach with
  the operating systems it serves and adds a compatibility table: every
  git-driven capability (backup, bridge mode, restore, hook triggers)
  works wherever git does; only `--schedule` needs systemd and is
  therefore Linux-only today, with hook triggers or any external
  scheduler running `run --all` as the documented alternative elsewhere.

### Added
- Hook trigger for bridged branches: `--trigger reference-transaction`
  (git ≥ 2.28) backs a bridged branch up the moment a `git fetch` records
  a new upstream tip in its remote-tracking ref, complementing schedules
  with fetch-driven immediacy. The generated hook acts only on committed
  transactions that touched `refs/remotes/*`, stays pure-shell on git's
  hot path, and cannot recurse — everref's own fetches run with
  `core.hooksPath` neutralised and `EVERREF_INTERNAL` set. Trigger
  validation is now branch-kind-aware everywhere (config parse, `add`,
  the reconciler), and `add` refuses the trigger on a git too old to
  ever fire it.
- Release automation: pushing a `v*` tag runs the full test suite and
  publishes prebuilt binaries (Linux/macOS, amd64/arm64, with man pages
  and checksums) to the GitHub releases page via GoReleaser; the README
  Install section documents the download-and-verify steps.

## [1.0.0] - 2026-07-16

### Changed
- Integration tests rebuilt as nine feature-scoped suites plus a shared
  helper library and a runner with `--help` documenting the suite's exact
  filesystem footprint (everything inside one temporary directory; git
  global config and systemctl fully isolated). Function-per-test with
  spelled-out names, no abbreviations, long command-line flags wherever a
  long form exists, and clean `shellcheck`/`shfmt` (`make lint-shell`,
  wired into `make ci`). Each suite runs isolated and verifies the
  append-only invariant itself.
- Documentation restructured along Diátaxis lines: the operator manual
  became focused pages (getting started, configuration, triggers, restore,
  everyday use, troubleshooting) behind a documentation index; the design
  document gained a table of contents.
- README states the project's status as complete and adds an AI-assisted
  development disclosure: all code is AI-generated, not fully human-
  reviewed, with adversarial AI review and the test suite as the stated
  mitigations.

### Fixed
- Push rejections wording `incorrect old value provided` — receive-pack's
  phrasing for a ref that moved mid-transaction — is now classified as a
  retryable lost race. The rebuilt concurrency suite caught a real run
  failing on it; previously such a race could fail a run instead of being
  re-decided.

### Added
- `make staticcheck` (optional deeper Go analysis; the tree is clean under
  it) and `make lint-shell`.

## [0.4.0] - 2026-07-16

### Added
- Tag backup (design §2.1, §7): `tags --remote <backup> on|off
  [--source local|<remote>]` declares tag sources per backup remote; every
  non-hook run then records tag creations, moves, and deletions in the same
  append-only event log. A moved tag always starts a new lineage (git
  refuses in-place updates under refs/tags/, so tags have no fast-forward),
  annotated tag objects are preserved verbatim, and bridged tags flow
  through the transient mirror namespace — never the repository's own
  refs/tags/. `list` shows tag sources; `status --all` includes tags.
- `expire` (design §12): purely local housekeeping — deletes named local
  branches only after a read-only check confirms their tips are contained
  in the active lineage on every configured backup remote; always prunes
  transient mirror refs; `--before` ('6 months ago', a date, or unix
  seconds) prunes old background logs. Refuses the current branch, bridged
  refs, unprotected branches, and anything it cannot verify.
- Man pages (`everref.1`, `git-everref.1` — `git help everref` works once
  installed) and a `make install` target that places the binary, the
  git-everref link, and the man pages under `~/.local` (PREFIX
  overridable). Shell completions documented (`everref completion`).

### Fixed
- `expire` deletes with an old-value guard (`update-ref -d <ref> <tip>`),
  so a branch that moves between verification and deletion is refused
  atomically instead of deleted at an unverified tip; and it refuses
  branches checked out in *any* worktree, matching the protection
  `git branch -d` enforces but raw ref deletion would bypass.
- Multi-remote reconciliation compares tag lineages by exact object
  identity: two different annotated tag objects at the same commit now
  conflict (exit 3) instead of silently merging through commit-peeled
  ancestry.
- A tag whose name uses a reserved component warns once per run instead of
  failing every run until renamed; a run targeting explicit refs no longer
  sweeps all tag sources (default, `--all`, and timer runs still do).

## [0.3.0] - 2026-07-15

### Added
- Trigger reconciler (design §8): `add --trigger post-commit|pre-push`
  installs a clearly-marked block in the repository's effective hooks
  directory (`core.hooksPath` respected; existing hook content preserved,
  non-shell hooks refused with the block printed for manual merging), and
  `add --schedule <calendar>` maintains a systemd user timer/service pair
  per distinct cadence, validated with `systemd-analyze calendar`.
  Artifacts are derived state: every everref invocation — even read-only
  `list` — reconciles them against config, healing drift; removing the
  last declaration that needs a mechanism removes the mechanism; `reset`
  removes everything.
- Hook-triggered runs are detached and backgrounded: the developer's git
  command returns immediately, output lands under `.git/everref/logs/`, a
  failure is persisted to `.git/everref/last-run.log` and surfaced on the
  next foreground command, and any successful run clears it.
- `run --trigger <event>` backs up the event-relevant branches
  (post-commit: the current branch if marked; pre-push: the pushed
  branches, falling back to all marked ones); `run --schedule <expr>`
  backs up the branches carrying exactly that cadence. A timer firing for
  a deleted repository or a dropped cadence removes its own units.
- `rm --trigger <event>` / `rm --schedule` drop a single declaration.

### Fixed
- The hook-neutralising override every internal git call carries is no
  longer read back as the user's `core.hooksPath` when resolving the
  hooks directory.
- Read-only commands (`list`, `status`, `log`) degrade a reconciliation
  failure — e.g. a hook file needing manual attention — to a warning
  instead of aborting; mutating commands still insist.
- Unit rendering refuses control characters in the repository path, binary
  path, and calendar expression, closing a directive-injection hole a
  newline-bearing path could open.
- A repository moved on disk retires the units generated under its old
  path at its next everref command, via a small unit-name ledger under
  `.git/everref/` (design §8.3's repair promise, now actually kept).
- Symlinked and directory hooks are refused with the printed block instead
  of being silently replaced or failing with a raw error; `last-run.log`
  writes and clears are serialised under the run lock.

## [0.2.0] - 2026-07-15

### Added
- `everref restore`: recreates every currently-active branch and tag from
  the backup's event log; never overwrites an existing ref, never pushes to
  any remote. In a repository without everref config (a fresh clone of a
  backup), `--remote <name>` selects the remote to read.
- `restore --at <time>`: reconstructs the state as of a past moment by
  replaying the journal, with a documented committer-date fallback for
  journal-less (foreign) backups. `--branches`/`--tags` limit scope;
  `--include-deleted` materialises tombstoned refs.
- Multi-remote reconciliation: logs are compared by containment — event
  names play no part, since each remote names its lineages independently —
  merging stale or late-linked remotes and aborting with exit 3, before any
  write, when remotes genuinely conflict; `--remote` overrides.
  `restore --dry-run` doubles as a read-only integrity check. A review
  round hardened the lifecycle rules: tombstones at different tips of one
  lineage merge (a remote that missed a fast-forward is stale, not
  conflicting), a recreation at an unchanged tip beats a staler "deleted"
  view, and a terminal deletion never absorbs activity observed at the same
  moment or later — equal observation times count as ambiguous, since
  same-second bursts bump event names ahead of the clock.
- A true concurrent-clones integration test (parallel `run` racing at one
  backup remote), plus restore integration coverage: recreation, never-
  overwrite, `--at` in fresh clones, `--include-deleted`, stale-remote
  merge, and the conflict abort.

### Changed
- Design §6.1 corrected while implementing: per-remote journals are
  independent chains (a remote linked later starts a fresh one), so
  journals take no part in conflict detection; and event-log reconciliation
  is defined by tip containment rather than event-name equality, because
  names are only unique per remote.
- `status --porcelain` vocabulary: `deleted` now means a *recorded*
  tombstone; a deletion the next run would record is `delete-pending`.

### Fixed
- Journal appends follow the same retry policy as event pushes: only
  race-shaped rejections are retried; a permanent remote refusal is
  reported immediately.
- Equal-timestamp events (possible with several clones writing in the same
  second) now order deterministically, so the active-lineage selection can
  no longer flap between runs.
- Exit code 2 is honoured for every usage error, including cobra-generated
  ones (unknown command, missing required flag).
- A push rejected on every retry no longer prints success-formatted output;
  permanent remote rejections (e.g. a declining hook) are reported once
  instead of being retried as races.
- The run lock now lives in the git *common* directory, so linked worktrees
  of one repository serialise against each other.
- Empty config values (`remote`, `schedule`) are rejected as configuration
  errors naming the offending section, instead of failing at runtime.
- A checked-out branch named like a ref namespace (e.g.
  `remotes/origin/main`) is resolved as itself, never as a bridged ref.
- The bridged source tip is read back after the fetch, closing the window
  where an advertised-but-never-fetched commit could fail the run.
- A tombstone re-reads the lineage tip just before pinning it, narrowing the
  race with a concurrent fast-forward.
- `status` says "fetched" only when a fetch actually ran, and shows a
  distinct "DELETED (recorded as …)" state once a tombstone exists.

### Added
- Unit tests for the git command layer (push-rejection parsing and
  retryability, branch detection, ls-remote parsing) and for equal-timestamp
  determinism; integration coverage for usage exit codes and config errors.

## [0.1.0] - 2026-07-15

### Added
- Core backup engine (design §3–§5): append-only event log per protected
  ref, lineage fast-forwards, divergence handling with frozen lineages,
  deletion tombstones, and per-ref journals for exact point-in-time state.
- Commands: `add`, `rm`, `list`, `run`, `status`, `log`, `reset`.
- Local and bridged (remote-source) branch protection; an unreachable
  source remote is an error, never a deletion.
- Concurrent-clone safety: decisions from the backup remote's live state,
  push-race retries, journal contention handling.
- Reserved-name validation, short-name resolution with ambiguity errors,
  and rejection of a config that spells one ref two ways.
- Unit tests for all pure logic and an end-to-end integration suite that
  verifies the append-only invariant against real repositories.

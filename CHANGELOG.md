# Changelog

All notable changes to everref are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project
adheres to [Semantic Versioning](https://semver.org/).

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

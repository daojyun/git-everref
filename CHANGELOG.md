# Changelog

All notable changes to everref are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project
adheres to [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Changed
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

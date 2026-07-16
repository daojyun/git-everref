# everref — Design Document

`everref` is a single-binary utility that runs **inside a live development
repository** and copies selected branches (and tags) to one or more
**backup remotes** as an **append-only event log** of git refs. Its guarantee:
the backup only ever *grows* — it never deletes, overwrites, or force-updates
anything. When history is rewritten, `everref` does not follow the rewrite; it
records the new history as a new event and leaves the old one intact. From that
log, the branches and tags active at any past moment can be reconstructed.

A protected branch may be a **local branch** or a **branch of one of the
repository's fetch remotes**. In the second case `everref` fetches the branch
first and then backs it up — the local clone acts as a **bridge** that carries
an upstream repository (a GitHub project, a colleague's server) into the
append-only backup without any local branch existing at all (§2.1).

**Contents:** [1. A utility, not a system](#1-a-utility-not-a-system) ·
[2. What is backed up](#2-what-is-backed-up) ·
[3. Correctness comes from the remotes](#3-correctness-comes-from-the-remotes-never-from-a-local-cache) ·
[4. Strictly additive](#4-core-principle-strictly-additive) ·
[5. The event log](#5-the-event-log) ·
[6. Restore](#6-restore) ·
[7. Configuration](#7-configuration--plain-git-config) ·
[8. Triggers](#8-triggers--declarative-config-derived-mechanisms) ·
[9. Git-native conventions](#9-git-native-conventions) ·
[10. Command-line interface](#10-command-line-interface) ·
[11. Implementation and testing](#11-implementation-and-testing) ·
[12. Operational cost, expire](#12-operational-cost-and-expire-local-only) ·
[13. Deliberate limits](#13-deliberate-limits)

## 1. A utility, not a system

`everref` is a command you invoke, not a service you operate. It has no daemon, no
database, no account, and no server component. It relies entirely on tools already
present — `git`, git's hook mechanism, and the platform's user-level scheduler
(systemd timers on Linux, the same mechanism `git maintenance` uses) — and stores
its settings in git's own configuration. Two consequences follow: there is nothing
to administer and it runs entirely as the ordinary user (**no `sudo`**), and
removing it leaves the repository exactly as it was.

Every action is a plain git command it can print, so its behaviour is always
inspectable. Because the binary is named `git-everref`, git itself runs it
as `git everref …` — that is how git discovers subcommands.

**A good tool of this kind should** do one thing, compose with plain git, keep its
state in git refs and git config rather than a private store, never block or fail a
developer's git operation, and be able to restore what it saved. **It should not**
modify tracked files, the index, `HEAD`, or any local ref as a side effect (the
explicit `restore` and `expire` commands are the sole exceptions: they create or
delete local refs, and only when the operator invokes them); delete or overwrite
anything on the backup; handle credentials or depend on a hosting platform; or
clutter `git status`.

## 2. What is backed up

Everything durable in a repository is reachable from its refs and is transferred by
a push:

- **Commits**, and through them the **trees and blobs** they reference — the full
  content of every file and the directory structure at every revision.
- **Branches** — local `refs/heads/*`, or remote-tracking `refs/remotes/*` of a
  configured fetch remote (§2.1), whichever the user chooses to protect.
- **Tags** — local `refs/tags/*`, lightweight and annotated, or the tags of a
  configured fetch remote (§2.1).

Pull requests, issues, wikis, hooks, reflogs, git notes, and uncommitted changes
are **not** backed up: they are not git object data or belong to a hosting
platform.

**Observation window.** `everref` records what exists when it runs; a ref created
and removed entirely between two runs is never seen. A short schedule or a commit
hook narrows this window.

### 2.1 Bridged refs: protecting a remote's branches and tags

Protecting `origin/main` means: on every run, `everref` first runs
`git fetch origin main` and then applies the ordinary backup decision (§5.2) to
the freshly updated remote-tracking tip. The clone thus bridges two remotes —
history flows *from* the source remote *through* the clone *to* the backup remote
— and the upstream repository is protected even if no one ever checks its
branches out locally.

Three rules keep the bridge sound:

- **Fetch first, always.** A bridged branch is never backed up from a stale
  tracking ref; every run refreshes it from the source remote before deciding.
- **Unreachable is not deleted.** If the fetch fails — network down, credentials
  missing — the branch is *skipped with an error*. A `deleted` event is recorded
  only when the source remote was successfully contacted and its advertised refs
  no longer include the branch. An outage can therefore never masquerade as a
  deletion.
- **The source remote is read-only.** `everref` only ever fetches from it; nothing
  is pushed back, and `restore` never writes to it (§6).

Tags bridge the same way. Naming a source remote for tag backup (§7) makes each
run fetch that remote's tags into a private, transient mirror namespace —
`refs/everref/mirror/<remote>/tags/*`, never the repository's own `refs/tags/` —
and apply the ordinary decision rules to them. All three bridge rules hold
unchanged: fetch first, an unreachable source is never a deletion, and the source
is read-only.

The local hook triggers make no sense for a bridged branch — no local
`git commit` or `git push` corresponds to upstream activity — so `add` rejects
them for remote sources. What *does* correspond is the fetch that carries
upstream activity into this clone: git (≥ 2.28) runs the
`reference-transaction` hook whenever a remote-tracking ref is updated, and the
trigger of that name backs a bridged branch up the moment a fetch records a new
upstream tip (§8.1). A schedule (or a manual `run`) remains the driver when the
clone fetches rarely.

## 3. Correctness comes from the remotes, never from a local cache

`everref` treats each backup remote as the single source of truth about what has
already been backed up. Every run re-reads a backup remote's current refs with
`git ls-remote` and fetches only the objects needed to test ancestry; this
transient data is never authoritative and is refreshed each run. Bridged refs
extend the same discipline to the *source* side: their tips are re-fetched from the
source remote on every run (§2.1).

This is what makes concurrent use safe. Several clones of one project may back up
to the same remote at the same time: each decides from the remote's live state, and
git's own rejection of any non-fast-forward push is the final safeguard, so a stale
or missing local view can never cause data loss — at worst it yields a harmless
duplicate lineage or journal entry.

## 4. Core principle: strictly additive

`everref` writes to a backup remote with only two operations — **create a new ref**
or **fast-forward an existing one**. It never deletes a ref and never forces an
update. Git enforces this on the client side: `git push` refuses any
non-fast-forward without `--force`, on every transport, with no server
configuration; a fast-forward only *adds* commits; and creating a ref cannot
disturb an existing one. A commit that has been backed up therefore stays reachable
forever. everref has **no command that deletes or rewrites a remote ref** — none,
including `expire`, which acts only on local state (§12), and `reset`, which only
removes local configuration and the artifacts derived from it (§8.4).

## 5. The event log

For each protected ref, `everref` keeps an append-only log of lifecycle events
under an `everref/` namespace on each backup remote. Every event is a separate
ref, and the path under `everref/` **mirrors the canonical ref path in the source
repository**, so local and bridged refs can never collide and the mapping back is
mechanical:

```
refs/heads/everref/heads/<branch>/<action>_<unix-timestamp>              local branch
refs/heads/everref/remotes/<remote>/<branch>/<action>_<unix-timestamp>   bridged branch
refs/tags/everref/tags/<tag>/<action>_<unix-timestamp>                   local tag
refs/tags/everref/remotes/<remote>/tags/<tag>/<action>_<unix-timestamp>  bridged tag
```

- `<action>` is `created` or `deleted`.
- `<unix-timestamp>` is the wall-clock time in seconds at which the event was
  observed — the same representation git uses for commit times: unambiguous and
  ordered. If two events for one ref would land in the same second, the second
  event's timestamp is incremented until the name is free, so names never collide.

All events for one ref are siblings inside its directory and every event carries a
suffix, so no ref is ever nested under another (which git forbids) — this holds
even for branch names like `main` and `main/sub`.

One clash the suffix rule cannot prevent: a ref whose *own name* ends in a
component shaped like a log entry (`fix/created_1752566400`, `tools/journal`)
would nest its directory beneath another ref's entry. The components `journal`,
`created_<digits>`, and `deleted_<digits>` are therefore **reserved**: `add`
refuses to protect a ref whose canonical path contains one, with an error that
says why (§13).

Example lifecycle for a local `main`:

```
everref/heads/main/created_1752566400     # first observed
everref/heads/main/created_1752739200     # history rewritten -> new lineage
everref/heads/main/deleted_1752912000     # branch removed locally
everref/heads/main/created_1753084800     # recreated -> active again
```

### 5.1 What each event ref holds

- A **`created_…`** ref begins a lineage, pointing at the tip observed then. It
  **fast-forwards** as the branch advances and **freezes** when a divergence begins
  a new `created_…`.
- A **`deleted_…`** ref is an immutable tombstone at the last observed tip.

### 5.2 The per-run decision, for one branch

Each run reads the branch's event log from the backup remote and finds the **active
lineage** — the newest `created_…` not followed by a later `deleted_…`. Let its tip
be `B` and the **source tip** be `S` — the local branch tip, or for a bridged
branch the remote-tracking tip after a successful fetch:

| Condition | Action |
|---|---|
| No log yet, or the branch exists again after a deletion | Create `created_<now>` at `S`. |
| `S` equals `B` | Nothing to do. |
| `S` is a proper ancestor of `B` — the branch was reset backwards | No event-ref change; append a `regressed` journal entry (§5.3), unless the journal's last entry already records `S`, so the timeline stays exact. |
| `B` is an ancestor of `S` | Fast-forward the active `created_…` to `S`. |
| `B` and `S` have diverged | Create `created_<now>` at `S` (new lineage). |
| Protected but absent (§2.1 defines "absent" for bridged), last event is a creation | Create `deleted_<now>` at `B`. |
| Bridged branch whose source remote is unreachable | Skip with an error; write nothing. |

Every write is one additive create or a fast-forward, so a run is safe to interrupt
and idempotent. Tags follow the same rules.

### 5.3 The journal — an exact timeline of tips

Events record lineage *boundaries*; a fast-forward moves the active `created_…`
ref without leaving any trace of where the tip stood in between. So that
point-in-time restore can be exact rather than inferred, every run that observes a
ref's tip move — including the backwards reset of §5.2, which changes no event
ref — appends one entry to that ref's **journal**:

```
refs/heads/everref/journal/<canonical-path>/journal
```

The fixed `journal` leaf keeps journal refs sibling-safe when one protected name
extends another (`main` and `main/sub`), exactly as the event suffixes do (§5).
Journals live under `refs/heads/` even for tags: git refuses any in-place update
of an existing ref under `refs/tags/`, and a journal must fast-forward on every
append.

A journal is an ordinary chain of tiny commits with an empty tree: each entry's
parent is the previous entry, its committer timestamp is the observation time, and
its message records what was observed — the action (`created`, `fast-forward`,
`regressed`, `deleted`), the lineage it belongs to, and the tip's object id. Appending is a
fast-forward push by construction, so the journal obeys the same additive rule as
everything else (§4); when two clones race to append, the loser fetches the new
head and re-appends on top. Entries name tips by object id only — reachability is
already guaranteed by the event refs, since a fast-forward keeps every earlier tip
as an ancestor and a frozen or tombstoned lineage pins the rest — so a journal
costs a few hundred bytes per recorded movement and nothing more.

In short: the event refs are the anchors that keep commits alive; the journal is
the timeline that says when each tip was seen. Restore uses both (§6).

## 6. Restore

Because the log is a totally ordered record of creations and deletions, the set of
refs active at any instant is recoverable; and because every commit carries a
committer timestamp and no commit is discarded, so is each ref's tip then.

- `everref restore` recreates every currently-active branch and tag at its
  lineage's current tip. A local branch is recreated under `refs/heads/…`; a
  bridged branch is materialised at its remote-tracking name under
  `refs/remotes/…` (which a later `git fetch` may overwrite, as any fetch may) —
  restore never pushes to the source remote. A bridged tag is materialised at
  `refs/tags/<tag>`. Restore **never overwrites**: any target ref that already
  exists at a different tip — branch, tag, or tracking ref — is skipped with a
  warning.
- `everref restore --at <time>` reconstructs an earlier state from the journal
  (§5.3): for each ref it takes the last journal entry at or before `<time>` and
  restores exactly the tip that entry recorded. The result is precise at
  **observation granularity** — the state as of the last backup run before
  `<time>`; under a hook trigger that is effectively per-commit. Only for a backup
  that lacks a journal (one written by some foreign tool) does restore fall back
  to the newest commit whose **committer** date is at or before `<time>`, and it
  says so, since committer dates can be forged by a rewrite.
- `--branches` / `--tags` limit scope; `--include-deleted` also materialises refs
  whose latest event is a deletion.
- `restore` reads the backup remotes recorded in config. In a repository with no
  everref config — typically a fresh clone of a backup made after a disaster —
  `--remote <name>` is required and names the git remote whose log to read.
- `everref log <ref>` prints a ref's event history.

### 6.1 Restoring from several backup remotes

When more than one backup remote is linked, `restore` reads the event log from
**all of them** and reconciles before writing anything:

- **Compatible logs merge.** For every ref, one remote's log may simply be a stale
  subset of another's: every tip it pins is equal to or an ancestor of a tip the
  other remote pins, and any deletion it records the other remote records too.
  Event names never take part in the comparison — each remote names its lineages
  independently, so equal names across remotes are coincidence and different
  names are routine. Staleness is the normal result of one remote having been
  offline for a while or linked later; restore uses the most complete view and
  reports which remote supplied it. Two lifecycle rules keep the comparison
  honest: a deletion one remote records is compatible with another's view when
  that other remote records a tombstone at the same tip *or a descendant of
  it* — the remotes simply watched different amounts of history before the same
  death (the reading assumes the usual monotonic history; a contrived
  delete–recreate-at-an-ancestor–delete-again dance can make
  `--include-deleted` pick the earlier death's tip) — and a view whose last
  observation is a deletion never absorbs a view whose activity was observed
  at the same moment or later. Observation times are compared across remotes
  under §13's sane-clock assumption, and equality is deliberately ambiguous:
  same-second bursts bump event names ahead of the wall clock (§5), so an
  equal timestamp proves nothing. A conflict caused by that ambiguity is
  transient — the next run records the current state and heals it.
  For tags the comparison is exact object identity, with no ancestry
  tolerance: a tag lineage's tip never moves, so a stale view's tips always
  match a fuller view's exactly — and ancestry would peel tag objects to
  their commits, silently merging two *different* tag objects that annotate
  the same commit, which is precisely a disagreement worth aborting over.
  Journals take no part in this comparison: each backup remote carries its own
  observation chain, and a remote linked later legitimately starts a fresh one,
  so differing journals are expected and prove nothing. Reconciliation judges
  event logs alone; `--at` replays the journal of whichever remote won. Among
  equally complete views the richer one wins deterministically — more events,
  then a journal, then a deeper journal, then name.
- **Conflicting logs abort.** If two remotes disagree in a way subsetting cannot
  explain — a tip one remote pins that no lineage of the other contains, or a
  recorded deletion the other cannot account for — `restore` writes nothing,
  prints a per-ref comparison of the disagreeing remotes, and exits with an
  error.
- **`--remote <name>` resolves it.** The user inspects the reported differences,
  chooses the remote they trust, and reruns `restore --remote <name>` to restore
  from that single source. The same flag also serves when a user simply prefers
  one source without any conflict.

This check is deliberate: silently restoring from an arbitrary remote could
resurrect an outdated state while a fresher one exists elsewhere.

The reconciliation is read-only until the moment refs are written, so
`restore --dry-run` doubles as an integrity check: it reads every backup remote,
cross-checks them, and reports what each holds — changing no branch or tag and
writing nothing to any remote (object fetches into the transient mirror
namespace may still occur, as on any read).

## 7. Configuration — plain git config

`everref` has no config format of its own. It uses two git-config section types,
mirroring git's own `[branch]`/`[remote]` split, and everything is readable and
writable with `git config`:

```ini
[everref "heads/<branch>"]             ; a protected local branch
    remote   = <backup-remote>          ; repeat for several destinations
    trigger  = post-commit              ; repeat: post-commit | pre-push
    schedule = hourly                   ; systemd calendar spec; this branch's cadence

[everref "remotes/<remote>/<branch>"]  ; a protected (bridged) remote branch
    remote   = <backup-remote>
    trigger  = reference-transaction    ; the only hook meaningful here (§2.1, §8.1)
    schedule = *:0/15

[everref-remote "<backup-remote>"]     ; per backup remote
    tags = local                        ; back up the repository's own tags to it
    tags = <source-remote>              ; also bridge that remote's tags (repeatable)
```

- **Section names are canonical ref paths** — `heads/…` for local branches,
  `remotes/…` for bridged ones — the same paths the event log uses (§5). On the
  command line, short names are accepted and resolved the way git resolves a
  refname (`refs/heads/` first, then `refs/remotes/`); a genuinely ambiguous name
  is an error that asks for the canonical form. Hand-written short-name sections
  are resolved the same way, and a config that spells the same ref two ways is
  rejected rather than merged silently.
- `remote` is a git **remote name**, not a URL — `everref` reuses git's existing
  remotes and credentials. A branch may name **several remotes** to back up to all
  of them. A ref is "protected" precisely when it has a `remote` entry.
- `trigger` names the git hook events that back this branch up (§8.1). Each
  branch kind has its own meaningful set — `post-commit` and `pre-push` for a
  local branch, `reference-transaction` for a bridged one — and a trigger
  outside it is rejected at parse time.
- `schedule` is a per-branch cadence in systemd calendar syntax — shorthands like
  `hourly` and `daily`, or full expressions like `*:0/15` or
  `Mon..Fri 09..18:00` — validated with `systemd-analyze calendar`. **Each branch
  carries its own schedule**; branches sharing an expression share one timer
  (§8.2).
- `tags` lists the **tag sources** backed up to that remote — `local` for the
  repository's own tags, a remote name to bridge that remote's tags (§2.1).
  Repeatable; absent means no tags.

Because config is read *through* git, precedence (system / global / local),
`[include]`, and `includeIf` all apply, and `-c <key>=<value>` overrides work like
git's. A team may commit a shared policy as a `.everref` file in git-config
format; each clone opts in once with `git config include.path ../.everref` —
git's own include mechanism — after which the file flows through the normal
config channel like everything else. A committed policy is inert until a user
includes it, and there is no everref-specific file flag.

## 8. Triggers — declarative config, derived mechanisms

Everything about *when* a branch is backed up lives in the config above: `trigger`
lines for hook events, a `schedule` line for time. The mechanical plumbing that
makes those declarations fire — hook snippets in `.git/hooks/`, systemd user units
— is a **derived artifact** that `everref` generates from config and keeps in
sync automatically. There is no `install-hook` or `install-timer` command to
remember, and nothing to clean up by hand: declare a trigger and the mechanism
appears; remove the last declaration that needs it and the mechanism disappears.

**Reconciliation** runs at the start of every `everref` invocation: the tool
compares the derived artifacts against config and repairs any drift — including
config edited directly with `git config`, a committed `.everref` policy newly
activated through `include.path` (§7), or a repository that was moved on disk (which invalidates the absolute
path inside a timer unit). Reconciliation is idempotent and takes effect even on
read-only commands like `list`; under `--dry-run` it only reports what it would
change. Derived artifacts contain **fixed content only** — a hook block that
invokes `everref run`, a unit that invokes `everref run` — never anything taken
from the config values themselves, and pushes can only go to remotes that already
exist in the local `.git/config`; a committed `.everref` file — inert until a
user includes it (§7) — therefore cannot inject commands or exfiltrate to an
attacker-supplied URL.

### 8.1 Git hooks

Three hook events are meaningful, split by branch kind: `post-commit` and
`pre-push` for local branches, and `reference-transaction` (git ≥ 2.28) for
bridged ones. The first `add --trigger <event>` installs a *generic* hook that
calls `everref run --trigger <event>`; when the last branch using that event is
removed, the hook block is removed again. When the hook fires, only the
**event-relevant** branches are considered: `post-commit` handles the current
branch if it is marked; `pre-push` reads the pushed refs from the hook's stdin
and handles each pushed branch that is marked; `reference-transaction` reads
the transaction's ref updates from stdin and handles each marked bridged
branch whose remote-tracking ref (`refs/remotes/<remote>/<branch>`) a
**committed** transaction touched — which is exactly what a `git fetch`
writes when upstream moved.

`reference-transaction` needs extra care, because git runs it for *every* ref
update in the repository, several times per transaction (`prepared`,
`committed`, `aborted`):

- The generated block is pure shell builtins on the hot path: it drains stdin
  in every state (git must never be left writing into a closed pipe), and
  spawns a process only for a committed transaction that touched
  `refs/remotes/*`.
- Acting on `committed` only means an aborted fetch triggers nothing, and the
  `prepared` invocation — whose nonzero exit would abort the user's
  transaction — never does anything that can fail. That includes expansion:
  every possibly-unset variable in the generated blocks carries a `:-`
  default, because the block may be appended into a user hook that enables
  `set -u`, where a bare `$EVERREF_INTERNAL` would itself be the fatal step.
- The backup run it spawns *fetches from the source remote and updates the
  very refs the hook watches*, so recursion is prevented structurally, twice
  over: internal git invocations run with `core.hooksPath` neutralised (the
  hook never executes) and set `EVERREF_INTERNAL` (the block exits at once if
  it somehow does).

Two safeguards make hooks safe:

- **Non-destructive install.** If a hook file already exists, `everref` never
  overwrites it — it appends a clearly-marked block. If it cannot do so cleanly,
  the `add` **fails as a whole** (no config is written) and prints the exact block
  to merge by hand, so config and hooks can never silently disagree. Removal
  strips only the marked block and leaves the rest of the file untouched.
- **No recursion.** `everref`'s own pushes to a backup remote would otherwise
  re-trigger `pre-push`, and its own fetches from a source remote would
  re-trigger `reference-transaction`. Internal git invocations therefore run
  with hooks disabled — an `EVERREF_INTERNAL` marker the generic hook honours
  by exiting immediately, and a neutralised `core.hooksPath`.

Hook-triggered runs are **detached and backgrounded**, so the developer's git
command returns at once and always succeeds; their output and any errors are written
to `.git/everref/logs/` rather than lost.

### 8.2 Schedules — systemd user timers, one per cadence

`everref` schedules the way modern git does (`git maintenance start` registers
systemd user timers on Linux): **no crontab**. For each distinct calendar
expression appearing in a repository's config, reconciliation maintains one
systemd **user** unit pair — a `.timer` with `OnCalendar=<expression>` and
`Persistent=true` (a missed firing runs at the next opportunity, e.g. after the
laptop wakes), and a `.service` whose `ExecStart` runs
`everref -C <repo> run --schedule '<expression>'`. That run backs up exactly the
branches whose `schedule` matches. Changing a branch's cadence, or removing the
last branch on a cadence, regenerates or removes the units and reloads the user
manager — all as the ordinary user, no `sudo`.

Consequences of this choice:

- **Per-branch cadence is natural**: `main` hourly, a bridged `origin/main` every
  15 minutes, `release` daily — three expressions, three timers, one config key
  each.
- **Logging goes to journald** (`journalctl --user -u 'everref-*'`); inspection
  uses standard tooling (`systemctl --user list-timers`).
- **Concurrent firings are safe**: every run takes a per-repository lock under
  `.git/everref/run.lock`, so overlapping timers and hook runs serialise instead
  of colliding; no external `flock` wrapper is needed.
- On platforms without systemd, the same derived-unit model maps onto the
  platform scheduler exactly as `git maintenance` does — launchd on macOS,
  Task Scheduler on Windows; systemd is the documented primary target.

### 8.3 Keeping the reconciler boring

Syncing declarative config to mutable external state — hook files everref does
not own outright, unit files, a live user manager — is where tools of this kind
usually rot: drift, races, and orphans. The reconciler is kept trivial **by
construction**, not by care:

- **It is a pure function, not a process.** The desired artifact set is computed
  from config alone, and reconciliation is a set difference — create these,
  remove those — never a stateful migration. Because artifact content is fixed
  (§8), the only variables are *which* hook events and *which* calendar
  expressions must exist; there is no version of "the artifact is right but its
  contents drifted" to reason about.
- **Ownership is explicit.** Everref touches only what carries its marker: the
  delimited block inside a hook file, and units named `everref-<repo-id>-*` —
  `<repo-id>` is a short, stable hash of the repository's canonical absolute
  path — that carry the path itself in the unit's `Description`. Marked artifacts may be rewritten or
  removed freely; unmarked content is never touched. Hooks are installed into the
  *effective* hooks directory — `core.hooksPath` is resolved first — so hook
  managers such as husky are coexisted with, not fought.
- **Every step is atomic or idempotent.** Unit files are written to a temporary
  path and renamed into place; `systemctl --user daemon-reload`, `enable --now`,
  and `disable --now` are all idempotent. A crash mid-reconcile leaves a state
  the next invocation simply converges from.
- **Concurrency reuses the existing lock.** Reconciliation runs under the same
  per-repository lock as backups (§8.2), so two invocations can never interleave
  their writes.
- **Orphans remove themselves.** A repository that was *moved* is repaired by the
  next everref command run inside it: unit names key on a hash of the repository
  path, so the repository keeps a small ledger of the unit names it generated
  (under `.git/everref/`, travelling with the move) and reconciliation retires
  any it no longer wants — the ledger is a cache, and losing it only means a
  stale unit waits for its own next firing instead. A repository that was
  *deleted* will never run a command — so the generated service covers that
  case: when a timer fires and everref finds its repository gone, or its
  calendar expression no longer in config, it disables and removes the very
  unit that started it. No artifact can outlive its reason for more than one
  firing.
- **Changes are visible.** Whenever reconciliation alters anything it says so in
  one line on stderr; under `--dry-run` it only reports. The tests in §11 pin the
  two invariants all of the above serves: reconciliation is idempotent, and it
  converges to the same artifacts from any starting state.

### 8.4 Complete removal: `everref reset`

`everref reset` deletes every `everref` and `everref-remote` config entry; the
reconciliation that follows then removes the now-orphaned hook blocks and timer
units. One command returns the repository to its pre-everref state — no hooks, no
units, no config — while the backup remotes keep everything ever recorded (§4).
(This replaces the earlier `uninstall` + `config reset` pair, whose split and
naming implied more machinery than actually exists.)

## 9. Git-native conventions

`everref` behaves like a git subcommand throughout:

- **Default target is the current branch**, as git does; a detached `HEAD` is an
  error, not a guess. `run --all` covers every protected ref explicitly.
- **Global options on (almost) every command:** `-C <path>` (operate as if started
  there), `-c <key>=<value>` (config override), `--dry-run`, `-q`/`--quiet`,
  `-v`/`--verbose`.
- **Human and machine output.** `run` mirrors `git push` porcelain (`[new]`,
  `[up to date]`, `->`); `status`, `list`, and `log` offer a stable `--porcelain`
  form for scripts. Exit codes are part of the interface: `0` success, `1` at
  least one ref failed or was skipped, `2` usage or configuration error, `3`
  restore aborted because backup remotes conflict (§6.1). A ref restore leaves
  alone *by design* — an existing ref it refuses to overwrite, a ref absent at
  the requested time — is a reported outcome, not a failure.
- **Pager and color** follow git's own (`core.pager`, `color.ui`).
- **Distribution as a git citizen:** installed as `git-everref` with a man page
  (`git help everref`) and shell completions.

**Logging and diagnostics** follow git's own conventions rather than a bespoke
system:

- **Foreground runs write to stderr** (honouring `-q`/`-v`); whatever invoked
  everref captures it. No private log file is written in the normal case, exactly
  as git does.
- **Scheduled runs rely on the scheduler**, like `git maintenance`: a systemd
  user timer sends output to journald, queryable with
  `journalctl --user -u 'everref-*'`.
- **Backgrounded hook runs follow git's `gc.log` pattern.** A detached run has no
  terminal, so on failure everref writes the diagnosis to `.git/everref/last-run.log`
  and **surfaces it on the next foreground everref command**, retrying only after an
  expiry (mirroring `gc.logExpiry`, default one day) and clearing it once a run
  succeeds — precisely how git avoids losing a backgrounded `gc --auto` failure.
- **Deep tracing is inherited from git.** Because everref is a git orchestrator,
  setting git's own `GIT_TRACE2` (or `trace2.normalTarget`) traces every git command
  it runs — to stderr, a file, or a directory — with nothing everref-specific to
  learn.

## 10. Command-line interface

| Command | Purpose |
|---|---|
| `everref add [refs…] --remote <name>… [--trigger <event>…] [--schedule <cal>]` | Protect local or remote branch(es); set destinations, hook events, cadence. Installs any needed hook/timer automatically. Refuses a ref that does not exist (locally, or on its source remote) or whose name uses a reserved component (§5). |
| `everref rm [refs…] [--remote <name>] [--trigger <event>] [--schedule]` | Stop protecting a ref, or drop one remote/trigger/schedule. Removes orphaned hooks/timers automatically. |
| `everref tags --remote <name> <on\|off> [--source <local\|remote>]` | Enable or disable a tag source — the repository's own tags, or a bridged remote's — for a backup remote. |
| `everref list` | Show protected refs, remotes, triggers, schedules, and tag scopes. |
| `everref run [refs…\|--all] [--trigger <event>] [--schedule <cal>]` | Back up the given/current/marked refs (fetching bridged ones first). |
| `everref status [refs…]` | Show each ref's state and active lineage; bridged tips are refreshed first, and nothing is written to any backup remote. |
| `everref log <ref>` | Show a ref's event history. |
| `everref restore [--at <time>] [--remote <name>] [--branches\|--tags] [--include-deleted]` | Recreate active, past, or deleted refs; reconcile across backup remotes (§6.1). |
| `everref expire [refs…] [--before <time>]` | Local housekeeping only; never deletes a remote ref (§12). |
| `everref reset` | Remove all everref config; derived hooks and timers vanish with it (§8.4). |

No command keeps private state; every run reconstructs what it needs from local
refs, git config, and the backup remotes' event logs.

## 11. Implementation and testing

- **A single Go binary**: a static executable, easy to cross-compile, with `git` as
  its only runtime dependency. It **shells out to the system `git`** (`os/exec`)
  rather than embedding a git library, so it reuses the user's git version, config,
  and credentials. CLI via `cobra`; no other significant dependencies. Estimated
  ~2,000–2,800 lines of Go plus tests (the scheduler/hook reconciler and the
  journal add a few hundred lines each over the original estimate).
- **Unit tests** cover the pure logic — event-log parsing and ordering, the
  per-branch decision table, lineage selection, canonical-name resolution and
  collision rejection, journal append and replay, multi-remote restore
  reconciliation, tag selection, `restore --at` tip selection, and the
  reconciler's plan (which hook blocks and unit files should exist for a given
  config) — with git and systemd accessed through small, mockable command layers.
  Property tests pin the reconciler's two invariants: idempotence, and convergence
  to the same artifacts from any starting state.
- **Integration tests** are Bash scripts that drive the real binary against real git
  repositories, simulating a user end to end. Backup remotes are ordinary bare
  repositories in local temporary directories (a plain path is a valid remote), and
  a second bare repository serves as a bridge *source*, so no network is needed.
  They assert on the backups' refs and verify invariants directly: after any
  sequence of commits, rewrites, deletions, source-remote outages, and concurrent
  runs from multiple clones, **every commit ever recorded stays reachable**,
  `restore` rebuilds the expected set, and `restore --at` reproduces exactly the
  tips the journal recorded — including the conflict abort when two backup remotes
  are made to disagree. Timer coverage asserts on the generated unit files rather
  than on systemd itself.

## 12. Operational cost, and `expire` (local only)

Append-only means a backup remote accumulates lineages and tombstones
indefinitely. This is intentional — it is what makes the guarantee absolute — and
**nothing everref does ever removes a remote ref.** Remote history is permanent.
For that reason a backup remote is best a **dedicated bare repository**; on a
hosting platform the `everref/*` refs would surface as ordinary branches in the
UI and could trip branch-protection rules.

`everref expire` is therefore a purely **local** housekeeping command, and its main
use is to tidy the *local* repository once work is safely backed up:

- Given one or more local branches, it first confirms their tips are recorded in the
  active lineage on **every** configured backup remote (a read-only check), then
  deletes the **local** branch to declutter. It refuses any branch that is not fully
  backed up, and it does not act on bridged refs — their lifecycle belongs to the
  source remote.
- It also prunes local everref artifacts — the transient mirror refs under
  `refs/everref/mirror/*`, any refs left by a past `restore`, and old files under
  `.git/everref/logs/` beyond `--before`.

It is operator-initiated and never automatic, and it never contacts a remote except
to *read* it for the safety check. The analogue is `git reflog expire` / `git gc`:
local cleanup, remote untouched.

## 13. Deliberate limits

- **No visibility between runs** — `restore --at` is exact at observation
  granularity (§5.3): it restores the state as of the last run before the given
  time, and can never know what a ref did between two runs. A hook trigger narrows
  the window to roughly per-commit; no design can remove it entirely, because a
  tip that was never observed was never backed up.
- **No wildcard selection, no git notes** — the protected set is always an explicit
  list of refs.
- **A few name components are reserved.** `journal`, `created_<digits>`, and
  `deleted_<digits>` cannot appear as a path component of a protected ref,
  because the log's own entries would nest under them (§5); `add` rejects such
  refs up front.
- **Event order trusts the observers' clocks.** Lineage order comes from the
  wall clock of whichever clone recorded the event; when several clones back up
  one branch, a skewed clock can make an older observation sort as newer and be
  chosen as the active lineage. Restore's cross-remote reconciliation compares
  observation times the same way when judging whether a recorded deletion is
  older than fresher activity (§6.1). Nothing becomes unreachable — every
  lineage stays pinned — but sane timekeeping is assumed.
- **A full clone is assumed.** Backing up from a shallow or partial (blobless)
  clone may force git to fetch missing objects before it can push them, or fail
  outright; a complete local clone is the supported configuration.
- **Timers follow the user session.** systemd user timers run while the user's
  manager is active; for backups on a machine the user is not logged in to,
  `loginctl enable-linger` is the standard, documented answer — the same caveat
  `git maintenance` carries.

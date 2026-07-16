# everref — Operator Manual

`everref` runs **inside a git repository you are actively working in** and copies
selected branches (and tags) to one or more **backup remotes** as an
**append-only event log**. Its promise: the backup only ever grows — it never
deletes, overwrites, or force-updates anything. If history is rewritten, it records
the new history as a new event and keeps the old one. From that log it can
**restore** the branches and tags active at any point in time.

You can protect a **local branch**, or a **branch of a remote you fetch from**
(such as `origin/main`): in that case everref fetches it first and then backs it
up, so one clone can bridge an upstream repository — a GitHub project, a team
server — straight into the backup, branches and tags alike.

It is a command you run, not a service you operate: no daemon, no database, no
account. It runs as your normal user (**no `sudo`**), stores its settings in git's
own configuration, and leaves no trace when removed. Because it is named `everref`,
you can invoke it as `git everref …`. See [design.md](design.md) for the reasoning.

> **Status.** This manual describes the complete tool. The core engine and
> restore — `add`, `rm`, `list`, `run`, `status`, `log`, `restore`, `reset` —
> are implemented; hook and timer triggers (§6), tag backup, and `expire`
> (§11) are on the roadmap in the [README](../README.md). Until the trigger
> reconciler lands, drive backups with `everref run`.

---

## 1. How it behaves, in one paragraph

Each run pushes the chosen branches and tags to their backup remote(s) under an
`everref/` namespace, using only fast-forwards and new-ref creations — never a
delete or a force. A remote-source ref is fetched fresh before each backup. A
normal update fast-forwards the active lineage; a rewritten history records a new
`created_<timestamp>` event and freezes the previous lineage; a disappearance
records a `deleted_<timestamp>` event. Decisions are made from the backup
remote's live state, never a local cache, so several clones can safely back up to
the same remote. A backup run never touches your working tree, index, `HEAD`, or
local branches, and never appears in `git status`; only the explicit `restore`
and `expire` commands ever create or delete local refs, at your request.

---

## 2. Install (no sudo)

One self-contained Go binary whose only runtime dependency is the `git` you already
have.

```bash
go install github.com/daojyun/everref@latest      # straight onto ~/go/bin

# or from a checkout:
make build && install -Dm755 everref ~/.local/bin/everref
```

Invoke as `everref …`; to use it as a git subcommand (`git everref …`), also
link it as `git-everref` somewhere on your PATH:

```bash
ln -s ~/.local/bin/everref ~/.local/bin/git-everref
```

---

## 3. Requirements

- `git` (2.20 or newer).
- **The repository can already reach its remotes.** `everref` reuses your existing
  `git remote` entries and git's credentials; it never handles authentication:

  ```bash
  git remote add backup git@backup.example.com:acme/my-project.git
  ```

- For scheduled backups: a **systemd user session** (any normal Linux login has
  one). To keep timers firing on a machine you are not logged in to, enable
  lingering once: `loginctl enable-linger`.

---

## 4. Quick start

Run from the repository you want to protect. With no branch named, commands act on
the **current branch**, like git.

```bash
git everref add --remote backup                        # protect current branch -> one remote
git everref add main develop --remote backup --remote offsite   # two remotes at once
git everref add origin/main --remote backup            # bridge: fetch from origin, back up
git everref run --dry-run                              # preview
git everref run                                        # back up
```

A healthy first run mirrors `git push` output:

```
[main]         created_1752566400             [new] abc123f -> backup
[develop]      created_1752566400             [new] def456a -> backup
[develop]      created_1752566400             [new] def456a -> offsite
[origin/main]  created_1752566400             [new] 789abc1 -> backup
```

Confirm on a backup remote:

```bash
git ls-remote backup 'refs/heads/everref/*'
```

---

## 5. Configuration (plain git config)

`everref` stores everything as ordinary git-config keys — no separate file. There
are two kinds of entry, mirroring git's own `[branch]` / `[remote]` split. Section
names are canonical ref paths — `heads/…` for a local branch, `remotes/…` for a
remote-source branch — while the command line accepts the short names you'd type
anywhere in git:

```ini
[everref "heads/main"]            ; a protected local branch
    remote   = backup              ;   repeat for several destinations
    remote   = offsite
    trigger  = post-commit         ;   repeat: post-commit | pre-push
    schedule = hourly              ;   this branch's own cadence (systemd calendar)

[everref "remotes/origin/main"]   ; a protected remote branch (bridged)
    remote   = backup
    schedule = *:0/15              ;   every 15 minutes; hooks don't apply here

[everref-remote "offsite"]        ; per backup remote
    tags = local                   ;   back up your own tags to it
    tags = origin                  ;   ...and bridge origin's tags too (repeatable)
```

Manage it with the convenience commands, or with `git config` directly — they are
equivalent, because every everref invocation re-syncs hooks and timers to whatever
the config says (see §6):

```bash
git everref add main --remote backup --trigger post-commit
git everref tags --remote backup on               # back up your tags to this remote
git everref tags --remote backup on --source origin   # bridge origin's tags as well
git everref tags --remote offsite off             # no tags to this one
git everref list                                  # show refs, remotes, triggers, schedules

git config --get-all everref.heads/main.remote    # inspect raw
git everref rm main --remote offsite              # drop one remote
```

- `remote` is a git **remote name**, not a URL. A ref is protected exactly when
  it has a `remote` entry.
- Config is read *through* git, so global/local precedence, `[include]`, and
  `includeIf` apply, and `-c key=value` overrides work like git's. To share a policy
  with your team, commit the same keys as a `.everref` file and have each clone
  opt in once with `git config include.path ../.everref` — the file stays inert
  until someone includes it.
- Logs and the run lock live under `.git/everref/`, so they never show in
  `git status`.

---

## 6. Triggers — declare them; the plumbing manages itself

You declare *when* each branch is backed up in config — hook events and/or a
schedule. The plumbing (hook snippets, systemd timer units) is installed and
removed **automatically**: the first branch that needs a mechanism creates it, and
removing the last branch that uses it removes it again. There is nothing to
install by hand and nothing to forget to clean up. If you edit config directly
with `git config`, the next everref command of any kind (even `list`) re-syncs
the plumbing to match.

### Git hooks (local branches only)

Only `post-commit` and `pre-push` are meaningful — and only for local branches,
since nothing local fires when an upstream repository changes:

```bash
git everref add main --trigger post-commit     # hook appears automatically
git everref add release --trigger pre-push
git everref rm main --trigger post-commit      # last user gone -> hook block removed
```

When the hook fires, only the **event-relevant** branches are handled:
`post-commit` backs up the current branch if it's marked; `pre-push` backs up each
branch being pushed that's marked. Runs are **detached and backgrounded**, so your
`git commit` / `git push` returns instantly and always succeeds even if a remote is
offline. everref's own backup pushes never re-trigger your hooks.

Hooks land in the directory git actually uses — `core.hooksPath` is resolved
first — so hook managers such as husky keep working alongside. If a hook file
already exists, everref appends a clearly-marked block and preserves the rest; if
it cannot do that safely, the `add` fails cleanly (nothing is configured) and
prints the block to merge by hand. Following git's `gc.log`
behaviour, a *failed* background run is written to `.git/everref/last-run.log` and
**surfaced on your next `everref` command**, so a backgrounded failure is never
lost; it clears automatically once a run succeeds. For deep tracing, set git's own
`GIT_TRACE2` — every git command everref runs is traced, with nothing extra to
learn.

### Schedules (systemd timers, per-branch cadence)

Give each branch its own cadence with `--schedule`; everref maintains the systemd
**user** timers behind the scenes, the same way `git maintenance start` does — no
crontab involved:

```bash
git everref add main --schedule hourly            # once an hour
git everref add origin/main --schedule '*:0/15'   # every 15 minutes
git everref add release --schedule daily          # once a day
```

Accepted values are systemd calendar expressions — shorthands (`hourly`, `daily`,
`weekly`) or full forms (`Mon..Fri 09..18:00`); check one with
`systemd-analyze calendar '<expr>'`. Branches sharing an expression share one
timer. Timers carry `Persistent=true`, so a firing missed while the machine slept
runs at the next opportunity.

Inspect and follow them with standard tooling:

```bash
systemctl --user list-timers 'everref-*'          # what is scheduled, next run
journalctl --user -u 'everref-*' -f               # scheduled-run output
```

Overlapping runs are safe: everref serialises on a per-repository lock, so a slow
run and the next timer firing never collide. The units also look after
themselves: a timer that fires for a repository that no longer exists, or for a
cadence no longer present in config, removes its own unit instead of failing
forever.

---

## 7. Day-to-day

```bash
git everref status               # current branch, or name branches / use -C <path>
```

```
main         up to date                                                           active=created_1752566400  -> backup
develop      ahead (run will fast-forward)                                        active=created_1752566400  -> backup
develop      ahead (run will fast-forward)                                        active=created_1752566400  -> offsite
origin/main  fetched, up to date                                                  active=created_1752566400  -> backup
release      DIVERGED (run will start a new lineage; created_1752566400 freezes)  active=created_1752566400  -> backup
hotfix       DELETED (recorded as deleted_1752912000)                             -                          -> backup
```

- **up to date** / **ahead** — normal, safe cases; *ahead* means the next run
  will fast-forward the backup.
- **fetched, …** — a bridged branch whose tip was just refreshed from the
  source remote for this check.
- **DIVERGED** — history was rewritten; the next run starts a new lineage and
  freezes the current one. Handled, not an error.
- **DELETED** — the branch is gone (locally, or on its source remote); the next
  run records a deletion event, or one already is. An *unreachable* source
  remote never counts as deleted — the branch is skipped with an error instead.

`git everref log main` prints the full event history; `--porcelain` gives
script-friendly output for `status`, `list`, and `log`.

---

## 8. When a divergence happens

```
WARNING [release] history was rewritten.
        recorded everref/heads/release/created_1752739200;
        created_1752566400 is now frozen
```

Nothing was lost or moved. Inspect it if you like:

```bash
git fetch backup
git range-diff backup/everref/heads/release/created_1752566400 \
               backup/everref/heads/release/created_1752739200
```

No action is required for the backup to keep working.

---

## 9. Restore

```bash
git everref restore                       # recreate every currently-active branch and tag
git everref restore --branches            # branches only
git everref restore --at '2026-07-01 09:00'   # state as of that time, replayed from the journal
git everref restore --include-deleted     # also materialise removed refs, for inspection
git everref restore --remote offsite      # restore from this backup remote only
```

Local branches come back under `refs/heads/…`; bridged branches come back at
their remote-tracking names under `refs/remotes/…` — restore never pushes
anything to a source remote. Bridged tags come back at their own names under
`refs/tags/…`. Restore never overwrites: any branch, tag, or tracking ref that
already exists at a different tip is skipped with a warning.

`restore --at` replays the backup's built-in journal: each ref returns at exactly
the tip it had as of the last backup run before the given time. With a hook
trigger that is effectively per-commit precision; the only thing it cannot show
is movement between two runs, which was never observed. `--at` accepts RFC3339,
`2006-01-02 15:04[:05]`, `2006-01-02`, or `@<unix-seconds>`; formats without a
zone are read in your local time.

Restoring a ref never touches your working tree — if restore recreates the very
branch `HEAD` points at (typical in a fresh clone), run `git reset --hard`
afterwards to populate the files.

**With several backup remotes**, restore reads them all and cross-checks first.
A remote that is merely behind (offline for a while) is fine — the most complete
log wins and restore says which remote it used. If the remotes genuinely
*conflict* — the same event recorded at unrelated commits — restore stops without
writing anything and shows the disagreement per ref:

```
error: backup remotes disagree for 'heads/release'
  backup:  created_1752739200 -> 4f9c2d1
  offsite: created_1752739200 -> a81b33e
hint: inspect both, then choose one with 'everref restore --remote <name>'
```

Pick the remote you trust and rerun with `--remote`.

`restore --dry-run` runs the same cross-check without writing anything — a quick
way to audit that every backup remote is healthy and in agreement.

Rebuild a whole working set into a fresh clone after a disaster:

```bash
git clone git@backup.example.com:acme/my-project.git restored
cd restored && git everref restore --remote origin   # fresh clone: name the remote to read
```

Confirm nothing was lost — every recorded commit stays reachable:

```bash
git fetch --all && git fsck --full        # no reachable commit is ever missing
```

---

## 10. Working across repositories

Nearly every command accepts `-C <path>` (operate as if started there, like
`git -C`), `-c key=value` (per-invocation config override), `--dry-run`, and
`-q`/`-v`:

```bash
everref -C ~/work/my-project run --dry-run
```

---

## 11. Local cleanup with `expire`

The backup remote is permanent — **everref never deletes anything on a remote.**
`expire` is a purely **local** command: its main use is to remove local branches you
no longer need, once they are safely backed up.

```bash
git everref expire feature/old-thing           # delete the LOCAL branch, if fully backed up
git everref expire --before '6 months ago'     # also prune old local logs and mirror refs
```

Before deleting a local branch, `expire` confirms its tip is recorded on **every**
configured backup remote (a read-only check) and refuses otherwise. It never
contacts a remote to delete anything, and it does not act on bridged refs — their
lifecycle belongs to the source remote.

---

## 12. Troubleshooting

| Symptom | Cause | What to do |
|---|---|---|
| `run` reports errors | A backup remote is unreachable, or access is not configured in git | Check `git ls-remote <remote>`; the next run retries |
| A bridged branch was skipped | Its source remote could not be fetched | Check `git fetch <remote>`; no deletion is ever recorded for an outage |
| A run seems skipped | A previous run holds the lock | Expected if a run overran; it self-heals |
| Nothing pushed, no error | The branch is already logged on the backup | Expected |
| A branch shows `DELETED` | It was removed locally (or on its source remote) | Expected; recreate it and the next run logs a new `created_` |
| `add --trigger` refuses | An existing hook can't be extended safely | Merge the printed snippet into your hook, then rerun the `add` |
| `add` rejects a ref name | A component is reserved (`journal`, `created_<n>`, `deleted_<n>`) | Rename the branch — the backup's own log entries would nest under it |
| A timer never fires when logged out | systemd user timers follow your session | `loginctl enable-linger` once on that machine |
| Timers broke after moving the repository | Units embed the old path | Run any everref command inside the repo; re-sync fixes them |
| A timer belongs to a deleted repository | The unit is orphaned | Nothing — its next firing removes the unit itself |
| `restore` skipped a tag | A different local tag holds that name | Move or delete your local tag, then rerun restore |
| `restore` aborts: remotes disagree | Backup remotes hold conflicting logs | Inspect the printed diff, rerun with `--remote <name>` |
| `run` errors on detached HEAD | No current branch to act on | Name a branch, or check one out |
| everref reports a past background failure | A detached hook run failed earlier | Read `.git/everref/last-run.log`; it clears once a run succeeds |

**The one rule for operators:** never force-push, delete, or rewrite anything under
`everref/` on a backup remote by hand. The guarantee rests on the backup being
append-only.

---

## 13. Remove it completely

```bash
git everref reset            # remove all everref config; hooks and timers go with it
```

One command: the config entries are deleted, and the automatic sync then removes
the hook blocks and systemd units that existed only to serve them. It never
affects what is already on a backup remote, and it leaves your repository exactly
as it was — no tracked files changed, no branches altered, nothing left in
`git status`.

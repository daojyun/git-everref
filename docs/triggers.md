# Triggers and schedules

You declare *when* each branch is backed up in config — hook events and/or a
schedule. The plumbing (hook snippets, systemd timer units) is installed and
removed **automatically**: the first branch that needs a mechanism creates
it, and removing the last branch that uses it removes it again. There is
nothing to install by hand and nothing to forget to clean up. If you edit
config directly with `git config`, the next everref command of any kind
(even `list`) re-syncs the plumbing to match.

## Git hooks

Local branches respond to your own git activity with `post-commit` and
`pre-push`:

```bash
git everref add main --trigger post-commit     # hook appears automatically
git everref add release --trigger pre-push
git everref rm main --trigger post-commit      # last user gone -> hook block removed
```

A bridged branch has no local commit or push to hook into, but git (2.28 and
newer) records every update of a remote-tracking ref through its
`reference-transaction` hook — and the trigger of that name listens exactly
there. The moment a `git fetch` or `git pull` writes a new upstream tip into
`refs/remotes/<remote>/<branch>`, the marked branches among the updated ones
are backed up:

```bash
git everref add origin/main --trigger reference-transaction
```

The trigger only sees upstream activity that a fetch brings into this clone;
give the branch a `--schedule` (below) instead — or as well — if this clone
fetches rarely.

When a hook fires, only the **event-relevant** branches are handled:
`post-commit` backs up the current branch if it's marked; `pre-push` backs
up each branch being pushed that's marked; `reference-transaction` backs up
each marked bridged branch whose tracking ref the fetch actually updated.
Runs are **detached and backgrounded**, so your `git commit` / `git push` /
`git fetch` returns instantly and always succeeds even if a remote is
offline. everref's own git commands never re-trigger your hooks — its backup
pushes don't fire `pre-push`, and the fetch inside a backup run doesn't fire
`reference-transaction` again.

Hooks land in the directory git actually uses — `core.hooksPath` is
resolved first — so hook managers such as husky keep working alongside. If
a hook file already exists, everref appends a clearly-marked block and
preserves the rest; if it cannot do that safely, the `add` fails cleanly
(nothing is configured) and prints the block to merge by hand.

Following git's `gc.log` behaviour, a *failed* background run is written to
`.git/everref/last-run.log` and **surfaced on your next `everref` command**,
so a backgrounded failure is never lost; it clears automatically once a run
succeeds. For deep tracing, set git's own `GIT_TRACE2` — every git command
everref runs is traced, with nothing extra to learn.

## Schedules (systemd timers, per-branch cadence)

Give each branch its own cadence with `--schedule`; everref maintains the
systemd **user** timers behind the scenes, the same way `git maintenance
start` does — no crontab involved:

```bash
git everref add main --schedule hourly            # once an hour
git everref add origin/main --schedule '*:0/15'   # every 15 minutes
git everref add release --schedule daily          # once a day
```

Accepted values are systemd calendar expressions — shorthands (`hourly`,
`daily`, `weekly`) or full forms (`Mon..Fri 09..18:00`); check one with
`systemd-analyze calendar '<expr>'`. Branches sharing an expression share
one timer. Timers carry `Persistent=true`, so a firing missed while the
machine slept runs at the next opportunity.

Inspect and follow them with standard tooling:

```bash
systemctl --user list-timers 'everref-*'          # what is scheduled, next run
journalctl --user -u 'everref-*' -f               # scheduled-run output
```

Overlapping runs are safe: everref serialises on a per-repository lock, so a
slow run and the next timer firing never collide. The units also look after
themselves: a timer that fires for a repository that no longer exists, or
for a cadence no longer present in config, removes its own unit instead of
failing forever — and a repository you move on disk repairs its units at the
next everref command run inside it.

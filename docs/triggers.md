# Triggers and schedules

You declare *when* each branch is backed up in config — hook events and/or a
schedule. The plumbing (hook snippets, systemd timer units) is installed and
removed **automatically**: the first branch that needs a mechanism creates
it, and removing the last branch that uses it removes it again. There is
nothing to install by hand and nothing to forget to clean up. If you edit
config directly with `git config`, the next everref command of any kind
(even `list`) re-syncs the plumbing to match.

## Git hooks (local branches only)

Only `post-commit` and `pre-push` are meaningful — and only for local
branches, since nothing local fires when an upstream repository changes:

```bash
git everref add main --trigger post-commit     # hook appears automatically
git everref add release --trigger pre-push
git everref rm main --trigger post-commit      # last user gone -> hook block removed
```

When the hook fires, only the **event-relevant** branches are handled:
`post-commit` backs up the current branch if it's marked; `pre-push` backs
up each branch being pushed that's marked. Runs are **detached and
backgrounded**, so your `git commit` / `git push` returns instantly and
always succeeds even if a remote is offline. everref's own backup pushes
never re-trigger your hooks.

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

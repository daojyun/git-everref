# Configuration

`everref` stores everything as ordinary git-config keys — no separate file.
There are two kinds of entry, mirroring git's own `[branch]` / `[remote]`
split. Section names are canonical ref paths — `heads/…` for a local branch,
`remotes/…` for a remote-source branch — while the command line accepts the
short names you'd type anywhere in git:

```ini
[everref "heads/main"]            ; a protected local branch
    remote   = backup              ;   repeat for several destinations
    remote   = offsite
    trigger  = post-commit         ;   repeat: post-commit | pre-push
    schedule = hourly              ;   this branch's own cadence (systemd calendar)

[everref "remotes/origin/main"]   ; a protected remote branch (bridged)
    remote   = backup
    trigger  = reference-transaction ; back up when a fetch updates the tracking ref
    schedule = *:0/15              ;   every 15 minutes

[everref-remote "offsite"]        ; per backup remote
    tags = local                   ;   back up your own tags to it
    tags = origin                  ;   ...and bridge origin's tags too (repeatable)
```

Manage it with the convenience commands, or with `git config` directly —
they are equivalent, because every everref invocation re-syncs hooks and
timers to whatever the config says (see [triggers](triggers.md)):

```bash
git everref add main --remote backup --trigger post-commit
git everref tags --remote backup on               # back up your tags to this remote
git everref tags --remote backup on --source origin   # bridge origin's tags as well
git everref tags --remote offsite off             # no tags to this one
git everref list                                  # show refs, remotes, triggers, schedules

git config --get-all everref.heads/main.remote    # inspect raw
git everref rm main --remote offsite              # drop one remote
```

## Rules worth knowing

- `remote` is a git **remote name**, not a URL. A ref is protected exactly
  when it has a `remote` entry.
- Config is read *through* git, so global/local precedence, `[include]`, and
  `includeIf` apply, and `-c key=value` overrides work like git's. To share
  a policy with your team, commit the same keys as a `.everref` file and
  have each clone opt in once with `git config include.path ../.everref` —
  the file stays inert until someone includes it.
- Logs and the run lock live under `.git/everref/`, so they never show in
  `git status`.

## Tags

Tag backup is declared **per backup remote**, not per tag: `local` backs up
the repository's own tags, a remote name bridges that remote's tags through
this clone. Every whole-repository run (default, `--all`, or a timer) then
records tag creations, moves, and deletions in the same append-only event
log branches use; a moved tag freezes its old lineage exactly like a
rewritten branch. Annotated tag objects are preserved verbatim, and bridged
tags never touch your own `refs/tags/`.

## Working across repositories

Nearly every command accepts `-C <path>` (operate as if started there, like
`git -C`), `-c key=value` (per-invocation config override), `--dry-run`, and
`-q`/`-v`:

```bash
everref -C ~/work/my-project run --dry-run
```

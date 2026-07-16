# Getting started

`everref` runs **inside a git repository you are actively working in** and
copies selected branches (and tags) to one or more **backup remotes** as an
**append-only event log**. Its promise: the backup only ever grows — it never
deletes, overwrites, or force-updates anything. If history is rewritten, it
records the new history as a new event and keeps the old one. From that log
it can [restore](restore.md) the branches and tags active at any point in
time.

You can protect a **local branch**, or a **branch of a remote you fetch
from** (such as `origin/main`): in that case everref fetches it first and
then backs it up, so one clone can bridge an upstream repository — a GitHub
project, a team server — straight into the backup, branches and tags alike.

It is a command you run, not a service you operate: no daemon, no database,
no account. It runs as your normal user (**no `sudo`**), stores its settings
in git's own configuration, and leaves no trace when removed. Because it is
named `everref`, you can invoke it as `git everref …`. See
[design.md](design.md) for the reasoning behind all of this.

## How it behaves, in one paragraph

Each run pushes the chosen branches and tags to their backup remote(s) under
an `everref/` namespace, using only fast-forwards and new-ref creations —
never a delete or a force. A remote-source ref is fetched fresh before each
backup. A normal update fast-forwards the active lineage; a rewritten
history records a new `created_<timestamp>` event and freezes the previous
lineage; a disappearance records a `deleted_<timestamp>` event. Decisions
are made from the backup remote's live state, never a local cache, so
several clones can safely back up to the same remote. A backup run never
touches your working tree, index, `HEAD`, or local branches, and never
appears in `git status`; only the explicit `restore` and `expire` commands
ever create or delete local refs, at your request.

## Install (no sudo)

One self-contained Go binary whose only runtime dependency is the `git` you
already have. The binary is named `git-everref`, so `git everref …` works
the moment it is on your `PATH` — that is how git discovers subcommands.

```bash
# a prebuilt binary from the releases page — see the README for the
# download-and-verify steps:
#   https://github.com/daojyun/git-everref/releases

go install github.com/daojyun/git-everref@latest      # straight onto ~/go/bin

# or from a checkout — binary, everref alias, and man pages in one go:
make install                                      # into ~/.local by default
```

Invoke as `git everref …` or via the `everref` alias; `git help everref`
opens the man page once installed. Shell completions come from the binary
itself:

```bash
everref completion bash > ~/.local/share/bash-completion/completions/everref
everref completion zsh; everref completion fish   # for other shells
```

## Requirements

- `git` (2.20 or newer).
- **The repository can already reach its remotes.** `everref` reuses your
  existing `git remote` entries and git's credentials; it never handles
  authentication:

  ```bash
  git remote add backup git@backup.example.com:acme/my-project.git
  ```

- For scheduled backups: a **systemd user session** (any normal Linux login
  has one). To keep timers firing on a machine you are not logged in to,
  enable lingering once: `loginctl enable-linger`.

## Quick start

Run from the repository you want to protect. With no branch named, commands
act on the **current branch**, like git.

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

## Backing up to a local folder

A backup remote does not have to be a server: any directory path works as
a git remote, so a second disk, a USB drive, or a network mount can hold
the backup. Create a **bare** repository there — a backup target needs no
working tree — and add it as an ordinary remote:

```bash
git init --bare ~/backups/my-project.git       # create the target once
cd ~/projects/my-project
git remote add backup ~/backups/my-project.git
git config --unset-all remote.backup.fetch     # recommended; see below

git everref add main --remote backup --trigger post-commit
git everref tags --remote backup on            # record tags too (optional)
git everref run --all                          # first backup, right now
```

The `--unset-all remote.backup.fetch` line is worth a word: it applies to
**any dedicated backup remote**, local folder or server. `git remote add`
installs a default fetch refspec that mirrors every ref you push into
`refs/remotes/backup/…` — so each everref event ref would reappear locally
in `git branch -r` and your GUI's branch list, one per lineage, forever.
A backup remote is push-only in everyday use, so it needs no fetch refspec;
everref itself is unaffected either way (it always fetches with explicit
refspecs), and so are `restore --remote backup` and `everref log`. If you
skipped this and the listing has already filled up, see
[troubleshooting](troubleshooting.md).

From here everything behaves exactly like a networked remote: the same
append-only event log, the same [triggers and schedules](triggers.md), the
same [restore](restore.md) — restoring from the folder is just cloning it
and running `git everref restore --remote backup`. Verify any time with:

```bash
git everref status --all
git ls-remote backup 'refs/heads/everref/*'
```

Choose the path deliberately. A folder on the **same disk** as the
repository protects against mistakes — a bad rebase, a deleted branch, a
force-push — but not against the disk failing. For hardware failure, put
the folder on a different device, or name a second, off-machine remote
alongside it: `--remote` is repeatable, and every protected ref may carry
several backup destinations.

## Next steps

- Make backups automatic: [triggers and schedules](triggers.md).
- Back up tags too, and share a team policy: [configuration](configuration.md).
- Know how to get things back before you need to: [restore](restore.md).

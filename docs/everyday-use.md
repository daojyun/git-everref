# Everyday use

## Reading `status`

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

- **up to date** / **ahead** — normal, safe cases; *ahead* means the next
  run will fast-forward the backup.
- **fetched, …** — a bridged branch whose tip was just refreshed from the
  source remote for this check.
- **DIVERGED** — history was rewritten; the next run starts a new lineage
  and freezes the current one. Handled, not an error.
- **DELETED** — the branch is gone (locally, or on its source remote); the
  next run records a deletion event, or one already is. An *unreachable*
  source remote never counts as deleted — the branch is skipped with an
  error instead.

`git everref log main` prints the full event history; `--porcelain` gives
script-friendly output for `status`, `list`, and `log`.

## When a divergence happens

```
warning: [release] history was rewritten; created_1752739200 records the
new history and created_1752566400 is now frozen (nothing was lost)
```

Nothing was lost or moved. Inspect it if you like:

```bash
# fetch the two lineages into a throwaway namespace that stays out of
# `git branch -r` (a backup remote needs no fetch refspec — see
# getting-started), compare, then drop the temporary refs:
git fetch backup '+refs/heads/everref/*:refs/inspect/*'
git range-diff refs/inspect/heads/release/created_1752566400 \
               refs/inspect/heads/release/created_1752739200
git for-each-ref refs/inspect --format='delete %(refname)' | git update-ref --stdin
```

No action is required for the backup to keep working.

## Local cleanup with `expire`

The backup remote is permanent — **everref never deletes anything on a
remote.** `expire` is a purely **local** command: its main use is to remove
local branches you no longer need, once they are safely backed up.

```bash
git everref expire feature/old-thing           # delete the LOCAL branch, if fully backed up
git everref expire --before '6 months ago'     # also prune old local logs and mirror refs
```

Before deleting a local branch, `expire` confirms its tip is recorded on
**every** configured backup remote (a read-only check) and refuses
otherwise — including a branch checked out in any worktree, or one whose
backups it cannot verify. It never contacts a remote to delete anything,
and it does not act on bridged refs — their lifecycle belongs to the source
remote.

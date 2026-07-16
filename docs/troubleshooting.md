# Troubleshooting

| Symptom | Cause | What to do |
|---|---|---|
| `run` reports errors | A backup remote is unreachable, or access is not configured in git | Check `git ls-remote <remote>`; the next run retries |
| A bridged branch was skipped | Its source remote could not be fetched | Check `git fetch <remote>`; no deletion is ever recorded for an outage |
| A run seems skipped | A previous run holds the lock | Expected if a run overran; it self-heals |
| Nothing pushed, no error | The branch is already logged on the backup | Expected |
| A branch shows `DELETED` | It was removed locally (or on its source remote) | Expected; recreate it and the next run logs a new `created_` |
| `add --trigger` refuses | An existing hook can't be extended safely | Merge the printed snippet into your hook, then rerun the `add` |
| `add` rejects a ref name | A component is reserved (`journal`, `created_<n>`, `deleted_<n>`) | Rename the branch — the backup's own log entries would nest under it |
| A tag is never backed up, with a warning | Its name uses a reserved component | Rename the tag; the run keeps succeeding meanwhile |
| A timer never fires when logged out | systemd user timers follow your session | `loginctl enable-linger` once on that machine |
| Timers broke after moving the repository | Units embed the old path | Run any everref command inside the repo; re-sync fixes them |
| A timer belongs to a deleted repository | The unit is orphaned | Nothing — its next firing removes the unit itself |
| `restore` skipped a tag | A different local tag holds that name | Move or delete your local tag, then rerun restore |
| `restore` aborts: remotes disagree | Backup remotes hold conflicting logs | Inspect the printed diff, rerun with `--remote <name>` |
| `run` errors on detached HEAD | No current branch to act on | Name a branch, or check one out |
| everref reports a past background failure | A detached hook run failed earlier | Read `.git/everref/last-run.log`; it clears once a run succeeds |
| `expire` refuses a branch | Tip not on every remote, checked out in a worktree, or unverifiable | Run `everref run <branch>` first, or detach the worktree |
| `git branch -r` fills with `backup/everref/…` | The backup remote's default fetch refspec mirrors every pushed event ref | See "A tidy branch list" below |
| Hook-triggered backups silently stopped | The everref binary moved or was reinstalled at a new path; hooks fail command-not-found (by design they never break your git commands) | Run any everref command in that repository — reconciliation rewrites the hooks with the current binary path. After moving/reinstalling the binary, do this once per repository |

**The one rule for operators:** never force-push, delete, or rewrite
anything under `everref/` on a backup remote by hand. The guarantee rests on
the backup being append-only.

## A tidy branch list

`git remote add` gives every remote a default fetch refspec
(`+refs/heads/*:refs/remotes/backup/*`), and git updates those tracking
refs **on push too** — so everref's own pushes make each event ref appear
in `git branch -r`, completion, and GUI clients, one per lineage, growing
forever. A backup remote is push-only in everyday use and doesn't need a
fetch refspec. Remove it, then delete the accumulated tracking refs:

```bash
git config --unset-all remote.backup.fetch
git for-each-ref 'refs/remotes/backup/everref' --format='delete %(refname)' |
  git update-ref --stdin
```

This touches only your local repository's tracking refs — nothing on the
backup remote — and everref keeps working unchanged: it always fetches with
explicit refspecs, and so do the inspection recipes in
[everyday use](everyday-use.md).

## If something must be removed from a backup

Append-only cuts both ways: a secret committed and backed up — with a
`post-commit` trigger, possibly *before* the rewrite that removed it — is
pinned on every backup remote. everref has no command to delete remote
state, deliberately. This is the one situation that calls for manual
surgery on a backup, and it costs the guarantee for that ref's history:

1. Rewrite the secret out locally first and back up the branch, so a clean
   new lineage exists.
2. On **each** backup remote, delete the affected ref's event and journal
   refs (for a branch `main`, everything under
   `refs/heads/everref/heads/main/` you need gone, plus
   `refs/heads/everref/journal/heads/main/journal` — the journal's commit
   messages don't contain file contents, but its entries point at the
   contaminated tips). On a bare folder remote:
   `git -C <backup> update-ref -d <ref>`; on a hosted remote:
   `git push backup --delete <ref>` (this is the documented exception to
   the one rule above).
3. Make the objects unreachable for real: on a bare folder remote run
   `git -C <backup> reflog expire --expire=now --all && git -C <backup> gc
   --prune=now`; a hosting platform prunes on its own schedule — contact
   its support if the timing matters.
4. The next `everref run` records a fresh `created_` event for the clean
   history. Events deleted in step 2 are gone from the log; `restore --at`
   times before the surgery no longer reproduce that ref.

## Remove everref completely

```bash
git everref reset            # remove all everref config; hooks and timers go with it
```

One command: the config entries are deleted, and the automatic sync then
removes the hook blocks and systemd units that existed only to serve them.
It never affects what is already on a backup remote, and it leaves your
repository exactly as it was — no tracked files changed, no branches
altered, nothing left in `git status`.

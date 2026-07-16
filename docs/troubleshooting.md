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

**The one rule for operators:** never force-push, delete, or rewrite
anything under `everref/` on a backup remote by hand. The guarantee rests on
the backup being append-only.

## Remove everref completely

```bash
git everref reset            # remove all everref config; hooks and timers go with it
```

One command: the config entries are deleted, and the automatic sync then
removes the hook blocks and systemd units that existed only to serve them.
It never affects what is already on a backup remote, and it leaves your
repository exactly as it was — no tracked files changed, no branches
altered, nothing left in `git status`.

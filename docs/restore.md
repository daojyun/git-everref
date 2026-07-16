# Restore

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
`refs/tags/…`. Restore never overwrites: any branch, tag, or tracking ref
that already exists at a different tip is skipped with a warning.

## Point-in-time restore

`restore --at` replays the backup's built-in journal: each ref returns at
exactly the tip it had as of the last backup run before the given time. With
a hook trigger that is effectively per-commit precision; the only thing it
cannot show is movement between two runs, which was never observed. `--at`
accepts RFC3339, `2006-01-02 15:04[:05]`, `2006-01-02`, or
`@<unix-seconds>`; formats without a zone are read in your local time.

Restoring a ref never touches your working tree — if restore recreates the
very branch `HEAD` points at (typical in a fresh clone), run
`git reset --hard` afterwards to populate the files.

## Several backup remotes

Restore reads them all and cross-checks first. A remote that is merely
behind (offline for a while) is fine — the most complete log wins and
restore says which remote it used. If the remotes genuinely *conflict* —
a recorded tip no lineage of the other remote contains — restore stops
without writing anything and shows the disagreement per ref:

```
error: backup remotes disagree for 'heads/release'
  backup:  created_1752739200 -> 4f9c2d1
  offsite: created_1752739200 -> a81b33e
hint: inspect both, then choose one with 'everref restore --remote <name>'
```

Pick the remote you trust and rerun with `--remote`.

`restore --dry-run` runs the same cross-check without writing anything — a
quick way to audit that every backup remote is healthy and in agreement.

## Disaster recovery

Rebuild a whole working set into a fresh clone:

```bash
git clone git@backup.example.com:acme/my-project.git restored
cd restored && git everref restore --remote origin   # fresh clone: name the remote to read
```

Confirm nothing was lost — every recorded commit stays reachable:

```bash
git fetch --all && git fsck --full        # no reachable commit is ever missing
```

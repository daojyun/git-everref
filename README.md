# everref

**Append-only backup for git branches and tags.** `everref` runs inside a
repository you already work in and copies selected refs to one or more
**backup remotes** as an event log that only ever grows: nothing on a backup
is ever deleted, overwritten, or force-updated. When history is rewritten,
the old history stays; when a branch is deleted, its last state stays. From
the log, the refs active at any past moment can be reconstructed.

It is a single binary with one runtime dependency — the `git` you already
have. No daemon, no database, no server component, no `sudo`, no credentials
of its own: every action is a plain git command, configuration lives in git
config, and removing everref leaves the repository exactly as it was.

```bash
git everref add --remote backup     # protect the current branch
git everref run                     # back it up
```

A protected ref can also be a branch of a remote you fetch from
(`origin/main`): everref fetches it first and backs it up, so one clone can
bridge an upstream project — a GitHub repository, a team server — straight
into the append-only backup.

## Why

`git push --mirror` follows deletions and force-pushes, so a mirror is only
as safe as the source. Hosting-platform "protected branches" guard one
platform's copy under that platform's rules. everref instead makes the
*backup* immune by construction: its only write operations are *create a new
ref* and *fast-forward an existing one*, and git itself refuses everything
else — on every transport, with no server configuration.

Every run decides from the backup remote's **live state**, never a local
cache, so several clones can safely back up the same project to the same
remote; git's rejection of non-fast-forward pushes is the final safeguard.

## How it works

For each protected ref, the backup remote holds an event log under an
`everref/` namespace, plus a journal recording when each tip was observed:

```
refs/heads/everref/heads/main/created_1752566400   # a lineage; fast-forwards as main advances
refs/heads/everref/heads/main/created_1752739200   # history was rewritten: new lineage, old one frozen
refs/heads/everref/heads/main/deleted_1752912000   # branch deleted: tombstone at its last tip
refs/heads/everref/journal/heads/main/journal      # timeline of every observed tip
```

A normal commit fast-forwards the active lineage. A rewrite starts a new
lineage and freezes the old one. A deletion writes a tombstone. A source
remote that cannot be reached is an **error, never a deletion** — an outage
cannot masquerade as intent. The full reasoning, invariants, and failure
analysis are in [docs/design.md](docs/design.md); day-to-day usage is in
[docs/manual.md](docs/manual.md).

## Status

The core backup engine is implemented and covered by unit and end-to-end
integration tests. The design ([docs/design.md](docs/design.md)) specifies
the complete tool; features land in this order:

| Version | Scope | State |
|---|---|---|
| v0.1 | Core engine: `add`, `rm`, `list`, `run`, `status`, `log`, `reset`; local and bridged branches; journals; concurrent-clone safety | **done** |
| v0.2 | `restore`, `restore --at`, multi-remote reconciliation — the log proves itself | **done** |
| v0.3 | Trigger reconciler: `--trigger` git hooks, `--schedule` systemd user timers | **done** |
| v0.4 | Tag backup (`tags` command), `expire`, man page, shell completions | planned |

## Install

Requires `git` ≥ 2.20. With Go installed:

```bash
go install github.com/daojyun/everref@latest
```

Or from a checkout:

```bash
make build && install -Dm755 everref ~/.local/bin/everref
ln -s ~/.local/bin/everref ~/.local/bin/git-everref   # enables `git everref …`
```

## Quick start

```bash
cd your-project
git remote add backup git@backup.example.com:acme/your-project.git

git everref add main --remote backup          # protect a branch
git everref add origin/main --remote backup   # bridge an upstream branch
git everref run --all --dry-run               # preview
git everref run --all                         # back up
git everref status --all                      # compare against the backup
git everref log main                          # event history
```

everref reuses your existing git remotes and credentials; the backup remote
is best a dedicated bare repository. Nothing everref does ever removes a
remote ref — see the [manual](docs/manual.md) for the one rule operators
must keep: never hand-rewrite anything under `everref/` on a backup.

## Development

```bash
make build          # build ./everref
make test           # unit tests (pure logic: decision table, naming, parsing)
make integration    # end-to-end tests against real git repositories
make ci             # gofmt + vet + everything above
```

The layout follows the design's separation of concerns:

```
internal/refpath    canonical ref paths, event names, reserved components
internal/gitx       thin exec layer over the system git (the only I/O path)
internal/gitcfg     declarative config in git config
internal/eventlog   pure core: snapshot parsing, lineages, the decision table
internal/journal    per-ref timeline commits
internal/backup     the run engine
internal/cli        cobra commands, git-style conventions
```

Exit codes are stable: `0` success, `1` at least one ref failed or was
skipped, `2` usage or configuration error.

## License

[MIT](LICENSE)

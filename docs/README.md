# everref documentation

The documentation follows the [Diátaxis](https://diataxis.fr/) idea: start
with the tutorial, reach for a how-to guide when you have a task, and read
the design document when you want to understand *why*.

| Read this | When |
|---|---|
| [Getting started](getting-started.md) | Installing everref and protecting your first branch |
| [Configuration](configuration.md) | What lives in git config: remotes, triggers, schedules, tag sources |
| [Triggers and schedules](triggers.md) | Backing up automatically on commit, push, or a timer |
| [Restore](restore.md) | Getting branches and tags back — current state or any past moment |
| [Everyday use](everyday-use.md) | Reading `status`, handling rewrites, local housekeeping with `expire` |
| [Troubleshooting](troubleshooting.md) | Symptoms, causes, and complete removal |
| [Design](design.md) | The full design: invariants, the event log, failure analysis |

The man page (`man everref`, or `git help everref` once installed) is the
command reference; `everref <command> --help` gives the same per command.

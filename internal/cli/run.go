package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/daojyun/git-everref/internal/backup"
	"github.com/daojyun/git-everref/internal/gitcfg"
	"github.com/daojyun/git-everref/internal/gitx"
	"github.com/daojyun/git-everref/internal/lockfile"
	"github.com/daojyun/git-everref/internal/reconcile"
)

func newRunCmd(o *options) *cobra.Command {
	var all, detach bool
	var trigger, schedule string

	cmd := &cobra.Command{
		Use:   "run [refs...]",
		Short: "Back up the given refs (default: the current branch)",
		Long:  "Backs each selected ref up to its configured backup remotes: bridged refs\nare fetched from their source remote first, and every write to a backup is\na new ref or a fast-forward — never a delete, never a force.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if (trigger != "" && (schedule != "" || all)) || (schedule != "" && all) {
				return usageErrorf("--trigger, --schedule, and --all exclude each other")
			}
			if detach {
				return o.spawnDetached()
			}
			g := o.git()

			// A timer that fires for a repository that no longer exists
			// removes the very unit that started it (design §8.3).
			if schedule != "" {
				if _, err := g.GitCommonDir(); err != nil {
					reconcile.RemoveUnitsForPath(o.chdir, "", schedule, reconcile.Options{
						Report: func(f string, a ...any) { fmt.Fprintf(o.stderr, "everref: "+f+"\n", a...) },
					})
					fmt.Fprintf(o.stderr, "everref: %q is not a repository; removed its orphaned timer units\n", o.chdir)
					return nil
				}
			}

			cfg, res, err := o.loadConfig(g)
			if err != nil {
				return err
			}
			o.warnStaleBackgroundFailure(g)

			var items []*gitcfg.Protected
			switch {
			case trigger != "":
				items, err = selectByTrigger(g, cfg, trigger, args)
			case schedule != "":
				for _, p := range cfg.Refs {
					if p.Schedule == schedule {
						items = append(items, p)
					}
				}
				if len(items) == 0 {
					// The cadence was dropped from config; the firing
					// unit removes itself (design §8.3).
					if err := o.syncUnderLock(g, cfg); err != nil {
						return err
					}
					fmt.Fprintf(o.stderr, "everref: no ref carries schedule %q any more; its units are gone\n", schedule)
					return nil
				}
			default:
				items, err = selectProtected(g, cfg, res, args, all)
			}
			if err != nil {
				return err
			}
			if len(items) == 0 {
				return nil // a hook fired for branches that are not marked
			}

			gitDir, err := g.GitCommonDir()
			if err != nil {
				return err
			}
			engine := &backup.Engine{G: g, Plan: o.dryRun}
			failed := 0
			err = lockfile.WithLock(gitDir+"/everref/run.lock", func() error {
				if err := o.reconcileNow(g, cfg); err != nil {
					return err
				}
				for _, p := range items {
					for _, r := range engine.Backup(p) {
						printRunResult(o.stdout, o.stderr, r, o.quiet)
						if r.Err != nil {
							failed++
						}
					}
				}
				// Tag sources are per backup remote, not per branch:
				// whole-repository runs (default, --all, timers) handle
				// them; a run targeting explicit refs stays targeted, and
				// hook runs skip them — no git hook fires on tag activity.
				if trigger == "" && (all || schedule != "" || len(args) == 0) {
					for _, backupRemote := range cfg.TagBackupRemotes() {
						for _, source := range cfg.TagSources[backupRemote] {
							failed += printTagResults(o, backupRemote, source, engine.BackupTags(backupRemote, source))
						}
					}
				}
				if failed == 0 && !o.dryRun {
					if p := lastRunLog(g); p != "" {
						_ = os.Remove(p) // a success clears the stale-failure marker (design §9)
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			if failed > 0 {
				return failuref("%d ref update(s) failed or were skipped", failed)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "back up every protected ref")
	cmd.Flags().StringVar(&trigger, "trigger", "", "hook mode: back up the branches marked with this trigger event")
	cmd.Flags().StringVar(&schedule, "schedule", "", "timer mode: back up the branches carrying exactly this cadence")
	cmd.Flags().BoolVar(&detach, "detach", false, "re-launch in the background and return immediately (used by hooks)")
	return cmd
}

// selectByTrigger picks the event-relevant branches (design §8.1):
// post-commit handles the current branch when it is marked; pre-push
// handles the pushed branches the hook passes as args, falling back to
// every marked branch when an earlier hook fragment drained stdin;
// reference-transaction handles the bridged branches whose remote-tracking
// refs the committed transaction touched, passed as <remote>/<branch>
// args. An unmarked branch is not an error — hooks fire repo-wide.
func selectByTrigger(g *gitx.Git, cfg *gitcfg.Config, trigger string, args []string) ([]*gitcfg.Protected, error) {
	switch trigger {
	case "post-commit", "pre-push", "reference-transaction":
	default:
		return nil, usageErrorf("unknown trigger %q; post-commit, pre-push, and reference-transaction exist", trigger)
	}
	var marked []*gitcfg.Protected
	for _, p := range cfg.Refs {
		for _, t := range p.Triggers {
			if t == trigger {
				marked = append(marked, p)
				break
			}
		}
	}
	if len(args) > 0 {
		// pre-push args are branch names, reference-transaction args are
		// <remote>/<branch> names — both are exactly Display().
		byName := map[string]bool{}
		for _, a := range args {
			byName[a] = true
		}
		var out []*gitcfg.Protected
		for _, p := range marked {
			if byName[p.Path.Display()] {
				out = append(out, p)
			}
		}
		return out, nil
	}
	if trigger == "post-commit" {
		name, ok, err := g.CurrentBranch()
		if err != nil || !ok {
			return nil, err
		}
		for _, p := range marked {
			if p.Path.Remote == "" && p.Path.Name == name {
				return []*gitcfg.Protected{p}, nil
			}
		}
		return nil, nil
	}
	return marked, nil
}

// spawnDetached re-launches this exact invocation (minus --detach) as a
// session leader with output captured to a log file, so the developer's
// git command returns at once and always succeeds (design §8.1).
func (o *options) spawnDetached() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	g := o.git()
	common, err := g.GitCommonDir()
	if err != nil {
		return err
	}
	logDir := filepath.Join(common, "everref", "logs")
	if err := os.MkdirAll(logDir, 0o777); err != nil {
		return err
	}
	logPath := filepath.Join(logDir, "run-"+time.Now().Format("20060102-150405.000000000")+".log")
	f, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer f.Close()

	var args []string
	for _, a := range os.Args[1:] {
		if a != "--detach" {
			args = append(args, a)
		}
	}
	child := exec.Command(exe, args...)
	// Execute on the resolved path — robust even if PATH or a profile
	// symlink changes mid-flight — but hand down the invocation identity:
	// the child reconciles too, and a child born with the resolved path
	// as its Args[0] would rewrite every trigger artifact back to the
	// versioned target on the first triggered run (see invokedExe).
	child.Args[0] = invokedExe()
	child.Stdout, child.Stderr = f, f
	child.Env = append(os.Environ(), "EVERREF_DETACHED_LOG="+logPath)
	child.SysProcAttr = detachAttr()
	return child.Start()
}

// printTagResults reports one tag source's results: changes line by line,
// the quiet majority as one summary, and the failure count back to the
// caller.
func printTagResults(o *options, remote, source string, results []backup.Result) (failed int) {
	unchanged := 0
	for _, r := range results {
		if r.Warning {
			fmt.Fprintf(o.stderr, "warning: [tag %s] %v\n", r.Ref.Name, r.Err)
			continue
		}
		if r.Err != nil {
			failed++
		}
		switch r.Outcome {
		case backup.OutcomeUpToDate, backup.OutcomeGone, backup.OutcomeNeverSeen:
			unchanged++
			continue
		case backup.OutcomeRetagged:
			would := ""
			if r.Planned {
				would = "would "
			}
			fmt.Fprintf(o.stdout, "%-14s %-30s [%sre-tagged] %s -> %s\n", "[tag "+r.Ref.Name+"]", r.Event, would, shortOID(r.NewOID), r.Remote)
			fmt.Fprintf(o.stderr, "warning: [tag %s] moved; %s records the new target and %s is frozen at %s (nothing was lost)\n",
				r.Ref.Name, r.Event, r.Frozen, shortOID(r.OldOID))
		default:
			printRunResult(o.stdout, o.stderr, r, o.quiet)
		}
	}
	if unchanged > 0 && !o.quiet {
		fmt.Fprintf(o.stdout, "%-14s %d tag(s) up to date -> %s\n", "[tags "+source+"]", unchanged, remote)
	}
	return failed
}

func printRunResult(out, errw io.Writer, r backup.Result, quiet bool) {
	name := "[" + r.Ref.Display() + "]"
	would := ""
	if r.Planned {
		would = "would "
	}
	switch r.Outcome {
	case backup.OutcomeUpToDate:
		if !quiet {
			fmt.Fprintf(out, "%-14s %-30s [up to date] -> %s\n", name, r.Event, r.Remote)
		}
	case backup.OutcomeNew:
		fmt.Fprintf(out, "%-14s %-30s [%snew] %s -> %s\n", name, r.Event, would, shortOID(r.NewOID), r.Remote)
	case backup.OutcomeFastForwarded:
		fmt.Fprintf(out, "%-14s %-30s [%sfast-forward] %s..%s -> %s\n", name, r.Event, would, shortOID(r.OldOID), shortOID(r.NewOID), r.Remote)
	case backup.OutcomeDiverged:
		fmt.Fprintf(out, "%-14s %-30s [%snew lineage] %s -> %s\n", name, r.Event, would, shortOID(r.NewOID), r.Remote)
		fmt.Fprintf(errw, "warning: %s history was rewritten; %s records the new history and %s is now frozen at %s (nothing was lost)\n",
			name, r.Event, r.Frozen, shortOID(r.OldOID))
	case backup.OutcomeRegressed:
		fmt.Fprintf(out, "%-14s %-30s [%sregressed] %s..%s (journal only) -> %s\n", name, r.Event, would, shortOID(r.OldOID), shortOID(r.NewOID), r.Remote)
	case backup.OutcomeDeleted:
		fmt.Fprintf(out, "%-14s %-30s [%sdeleted] tip %s -> %s\n", name, r.Event, would, shortOID(r.OldOID), r.Remote)
	case backup.OutcomeGone:
		if !quiet {
			fmt.Fprintf(out, "%-14s %-30s [deleted; already recorded] -> %s\n", name, r.Event, r.Remote)
		}
	case backup.OutcomeNeverSeen:
		if !quiet {
			fmt.Fprintf(out, "%-14s %-30s [absent; nothing recorded] -> %s\n", name, "", r.Remote)
		}
	case backup.OutcomeSkipped:
		fmt.Fprintf(errw, "error: %s skipped on %s: %v\n", name, r.Remote, r.Err)
		return
	}
	if r.Err != nil {
		fmt.Fprintf(errw, "error: %s on %s: %v\n", name, r.Remote, r.Err)
	}
}

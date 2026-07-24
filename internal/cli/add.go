package cli

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/daojyun/git-everref/internal/gitcfg"
	"github.com/daojyun/git-everref/internal/lockfile"
	"github.com/daojyun/git-everref/internal/reconcile"
	"github.com/daojyun/git-everref/internal/refpath"
)

func newAddCmd(o *options) *cobra.Command {
	var remotes, triggers []string
	var schedule string

	cmd := &cobra.Command{
		Use:   "add [refs...] --remote <backup>",
		Short: "Protect local or bridged branches",
		Long:  "Marks branches as protected so 'everref run' backs them up to the named\nbackup remotes. With no ref, the current branch is protected. A bridged\nref such as origin/main is fetched from its source remote before every\nbackup.",
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, t := range triggers {
				if t != "post-commit" && t != "pre-push" && t != "reference-transaction" {
					return usageErrorf("trigger %q: only post-commit, pre-push, and reference-transaction are meaningful (docs/design.md §8.1)", t)
				}
			}
			if schedule != "" {
				if err := validateSchedule(schedule); err != nil {
					return usageErrorf("%v", err)
				}
			}
			g := o.git()
			cfg, res, err := o.loadConfig(g)
			if err != nil {
				return err
			}
			o.warnStaleBackgroundFailure(g)

			available, err := g.Remotes()
			if err != nil {
				return err
			}
			for _, r := range remotes {
				if !slicesContains(available, r) {
					return usageErrorf("%q is not a configured git remote; add it first: git remote add %s <url>", r, r)
				}
			}

			var toResolve []refpath.RefPath
			if len(args) == 0 {
				name, ok, err := g.CurrentBranch()
				if err != nil {
					return err
				}
				if !ok {
					return usageErrorf("HEAD is detached; name a branch explicitly")
				}
				// The current branch is a local branch by definition;
				// constructing the path directly keeps a branch named
				// like a ref namespace (remotes/…) resolving to itself.
				toResolve = append(toResolve, refpath.RefPath{Kind: refpath.Branch, Name: name})
			}
			for _, a := range args {
				rp, err := res.Resolve(a)
				if err != nil {
					return usageErrorf("%v", err)
				}
				toResolve = append(toResolve, rp)
			}

			var paths []refpath.RefPath
			for _, rp := range toResolve {
				if rp.Kind == refpath.Tag {
					return usageErrorf("%s is a tag; tag backup is configured per backup remote: everref tags --remote <backup> on (docs/configuration.md)", rp.Display())
				}
				for _, t := range triggers {
					if slicesContains(gitcfg.TriggersFor(rp), t) {
						continue
					}
					if rp.Remote != "" {
						return usageErrorf("trigger %q makes no sense for the bridged branch %s — no local git command corresponds to upstream activity; use --trigger reference-transaction (fires when a fetch updates the tracking ref, git >= 2.28) or --schedule (docs/design.md §2.1)", t, rp.Display())
					}
					return usageErrorf("trigger %q makes no sense for the local branch %s — reference-transaction watches remote-tracking refs; use post-commit or pre-push (docs/design.md §8.1)", t, rp.Display())
				}
				if err := refpath.CheckName(rp.Canonical()); err != nil {
					return usageErrorf("cannot protect %s: %v", rp.Display(), err)
				}
				if err := g.CheckRefFormat(rp.SourceRef()); err != nil {
					return usageErrorf("%v", err)
				}
				if err := verifyExists(o, rp); err != nil {
					return err
				}
				paths = append(paths, rp)
			}

			// The reference-transaction hook does not exist before git
			// 2.28; installing it there would configure a backup that
			// never fires. An unparseable version is not a refusal.
			if slicesContains(triggers, "reference-transaction") {
				if major, minor, err := g.Version(); err == nil && (major < 2 || (major == 2 && minor < 28)) {
					return usageErrorf("git %d.%d has no reference-transaction hook; the trigger needs git 2.28 or newer", major, minor)
				}
			}

			// A hook everref cannot extend safely fails the add as a
			// whole, before any config is written (design §8.1).
			if len(triggers) > 0 {
				hooksDir, err := reconcile.HooksDir(g)
				if err != nil {
					return err
				}
				// The same path reconciliation will embed, so the check
				// judges exactly the block that would be written.
				exe := invokedExe()
				for _, t := range triggers {
					path := filepath.Join(hooksDir, t)
					if err := reconcile.CheckAppendable(path, reconcile.HookBlock(t, exe)); err != nil {
						return failuref("%v", err)
					}
				}
			}

			gitDir, err := g.GitCommonDir()
			if err != nil {
				return err
			}
			return lockfile.WithLock(gitDir+"/everref/run.lock", func() error {
				for _, rp := range paths {
					if o.dryRun {
						fmt.Fprintf(o.stdout, "would protect %s -> %s%s\n", rp.Display(), strings.Join(remotes, ", "), addSuffix(triggers, schedule))
						continue
					}
					if err := gitcfg.Protect(g, cfg, rp.Canonical(), remotes); err != nil {
						return err
					}
					if err := gitcfg.AddTriggers(g, cfg, rp.Canonical(), triggers); err != nil {
						return err
					}
					if schedule != "" {
						if err := gitcfg.SetSchedule(g, rp.Canonical(), schedule); err != nil {
							return err
						}
					}
					if !o.quiet {
						fmt.Fprintf(o.stdout, "protecting %s -> %s%s\n", rp.Display(), strings.Join(remotes, ", "), addSuffix(triggers, schedule))
					}
				}
				fresh, err := gitcfg.Load(g, res.Resolve)
				if err != nil {
					return err
				}
				return o.reconcileNow(g, fresh)
			})
		},
	}
	cmd.Flags().StringArrayVar(&remotes, "remote", nil, "backup remote to push to (repeatable)")
	cmd.Flags().StringArrayVar(&triggers, "trigger", nil, "git hook event that triggers a backup: post-commit | pre-push for local branches, reference-transaction for bridged ones (repeatable)")
	cmd.Flags().StringVar(&schedule, "schedule", "", "systemd calendar cadence for this branch (e.g. hourly, daily, *:0/15)")
	_ = cmd.MarkFlagRequired("remote")
	return cmd
}

// validateSchedule checks a calendar expression with systemd's own parser
// (design §7); on a machine without systemd-analyze, the expression is
// accepted and systemd itself becomes the arbiter when the timer loads.
func validateSchedule(expr string) error {
	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		return nil
	}
	if out, err := exec.Command(analyze, "calendar", expr).CombinedOutput(); err != nil {
		return fmt.Errorf("%q is not a valid systemd calendar expression (checked with systemd-analyze calendar):\n%s", expr, strings.TrimSpace(string(out)))
	}
	return nil
}

// addSuffix summarises the trigger declarations for add's output line.
func addSuffix(triggers []string, schedule string) string {
	var parts []string
	if len(triggers) > 0 {
		parts = append(parts, "on "+strings.Join(triggers, ", "))
	}
	if schedule != "" {
		parts = append(parts, "every '"+schedule+"'")
	}
	if len(parts) == 0 {
		return ""
	}
	return "  (" + strings.Join(parts, "; ") + ")"
}

// verifyExists refuses to protect a ref that does not exist: a local branch
// must resolve, and a bridged branch must be advertised by its source remote
// (design §10).
func verifyExists(o *options, rp refpath.RefPath) error {
	g := o.git()
	if rp.Remote == "" {
		_, ok, err := g.RevParse(rp.SourceRef())
		if err != nil {
			return err
		}
		if !ok {
			return usageErrorf("no local branch %q", rp.Name)
		}
		return nil
	}
	adv := rp.RemoteAdvertisedRef()
	refs, err := g.LsRemote(rp.Remote, adv)
	if err != nil {
		return failuref("cannot reach source remote %q: %v", rp.Remote, err)
	}
	if _, ok := refs[adv]; !ok {
		return usageErrorf("source remote %q does not advertise %s", rp.Remote, adv)
	}
	return nil
}

func slicesContains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

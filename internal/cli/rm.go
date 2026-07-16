package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/daojyun/git-everref/internal/gitcfg"
	"github.com/daojyun/git-everref/internal/lockfile"
)

func newRmCmd(o *options) *cobra.Command {
	var remote, trigger string
	var schedule bool

	cmd := &cobra.Command{
		Use:   "rm [refs...]",
		Short: "Stop protecting refs, or drop one remote, trigger, or schedule",
		Long:  "Removes protection from the named refs (default: the current branch).\nWith --remote, --trigger, or --schedule only that declaration is dropped\nand the ref stays protected. Hooks and timers no ref needs any more are\nremoved automatically. The backup remotes keep everything ever recorded.",
		RunE: func(cmd *cobra.Command, args []string) error {
			g := o.git()
			cfg, res, err := o.loadConfig(g)
			if err != nil {
				return err
			}
			o.warnStaleBackgroundFailure(g)
			items, err := selectProtected(g, cfg, res, args, false)
			if err != nil {
				return err
			}
			partial := remote != "" || trigger != "" || schedule
			for _, p := range items {
				if remote != "" && !slicesContains(p.Remotes, remote) {
					return usageErrorf("%s is not backed up to %q (its remotes: %v)", p.Path.Display(), remote, p.Remotes)
				}
				if trigger != "" && !slicesContains(p.Triggers, trigger) {
					return usageErrorf("%s has no %q trigger (its triggers: %v)", p.Path.Display(), trigger, p.Triggers)
				}
				if schedule && p.Schedule == "" {
					return usageErrorf("%s has no schedule", p.Path.Display())
				}
			}
			gitDir, err := g.GitCommonDir()
			if err != nil {
				return err
			}
			return lockfile.WithLock(gitDir+"/everref/run.lock", func() error {
				for _, p := range items {
					what := rmDescription(remote, trigger, schedule)
					if o.dryRun {
						fmt.Fprintf(o.stdout, "would drop %s from %s\n", what, p.Path.Display())
						continue
					}
					canonical := p.Path.Canonical()
					if !partial {
						if err := gitcfg.Unprotect(g, cfg, canonical, ""); err != nil {
							return err
						}
					} else {
						if remote != "" {
							if err := gitcfg.Unprotect(g, cfg, canonical, remote); err != nil {
								return err
							}
						}
						if trigger != "" {
							if err := gitcfg.DropTrigger(g, canonical, trigger); err != nil {
								return err
							}
						}
						if schedule {
							if err := gitcfg.DropSchedule(g, canonical); err != nil {
								return err
							}
						}
					}
					if !o.quiet {
						fmt.Fprintf(o.stdout, "dropped %s from %s\n", what, p.Path.Display())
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
	cmd.Flags().StringVar(&remote, "remote", "", "drop only this backup destination")
	cmd.Flags().StringVar(&trigger, "trigger", "", "drop only this hook trigger")
	cmd.Flags().BoolVar(&schedule, "schedule", false, "drop only the schedule")
	return cmd
}

func rmDescription(remote, trigger string, schedule bool) string {
	var parts []string
	if remote != "" {
		parts = append(parts, "remote "+remote)
	}
	if trigger != "" {
		parts = append(parts, "trigger "+trigger)
	}
	if schedule {
		parts = append(parts, "the schedule")
	}
	if len(parts) == 0 {
		return "protection"
	}
	return strings.Join(parts, ", ")
}

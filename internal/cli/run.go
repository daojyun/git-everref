package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/daojyun/everref/internal/backup"
	"github.com/daojyun/everref/internal/lockfile"
)

func newRunCmd(o *options) *cobra.Command {
	var all bool

	cmd := &cobra.Command{
		Use:   "run [refs...]",
		Short: "Back up the given refs (default: the current branch)",
		Long:  "Backs each selected ref up to its configured backup remotes: bridged refs\nare fetched from their source remote first, and every write to a backup is\na new ref or a fast-forward — never a delete, never a force.",
		RunE: func(cmd *cobra.Command, args []string) error {
			g := o.git()
			cfg, res, err := o.loadConfig(g)
			if err != nil {
				return err
			}
			items, err := selectProtected(g, cfg, res, args, all)
			if err != nil {
				return err
			}
			gitDir, err := g.GitCommonDir()
			if err != nil {
				return err
			}
			engine := &backup.Engine{G: g, Plan: o.dryRun}
			failed := 0
			err = lockfile.WithLock(gitDir+"/everref/run.lock", func() error {
				for _, p := range items {
					for _, r := range engine.Backup(p) {
						printRunResult(o.stdout, o.stderr, r, o.quiet)
						if r.Err != nil {
							failed++
						}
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
	return cmd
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

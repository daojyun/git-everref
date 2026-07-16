package cli

import (
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/daojyun/git-everref/internal/backup"
)

func newStatusCmd(o *options) *cobra.Command {
	var all, porcelain bool

	cmd := &cobra.Command{
		Use:   "status [refs...]",
		Short: "Show each ref's state against its backup remotes",
		Long:  "Compares each selected ref (default: the current branch) with the live\nstate of its backup remotes and reports what the next run would do.\nBridged tips are refreshed first; nothing is written to any backup remote.",
		RunE: func(cmd *cobra.Command, args []string) error {
			g := o.git()
			cfg, res, err := o.loadConfig(g)
			if err != nil {
				return err
			}
			o.warnStaleBackgroundFailure(g)
			if err := o.syncUnderLock(g, cfg); err != nil {
				return err
			}
			items, err := selectProtected(g, cfg, res, args, all)
			if err != nil {
				return err
			}
			engine := &backup.Engine{G: g, Plan: true}
			w := tabwriter.NewWriter(o.stdout, 2, 8, 2, ' ', 0)
			failed := 0
			for _, p := range items {
				for _, r := range engine.Backup(p) {
					if r.Err != nil && r.Outcome == backup.OutcomeSkipped {
						failed++
					}
					if porcelain {
						fmt.Fprintf(o.stdout, "%s\t%s\t%s\t%s\t%s\n",
							r.Ref.Canonical(), r.Remote, statusToken(r), r.Event, r.NewOID)
						continue
					}
					fmt.Fprintf(w, "%s\t%s\t%s\t-> %s\n",
						r.Ref.Display(), statusHuman(r), activeCol(r), r.Remote)
				}
			}
			if !porcelain {
				if err := w.Flush(); err != nil {
					return err
				}
			}
			if all {
				for _, backupRemote := range cfg.TagBackupRemotes() {
					for _, source := range cfg.TagSources[backupRemote] {
						results := engine.BackupTags(backupRemote, source)
						if porcelain {
							for _, r := range results {
								fmt.Fprintf(o.stdout, "%s\t%s\t%s\t%s\t%s\n",
									r.Ref.Canonical(), r.Remote, statusToken(r), r.Event, r.NewOID)
							}
							continue
						}
						failed += printTagResults(o, backupRemote, source, results)
					}
				}
			}
			if failed > 0 {
				return failuref("%d ref(s) could not be checked", failed)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "show every protected ref")
	cmd.Flags().BoolVar(&porcelain, "porcelain", false, "stable tab-separated output for scripts")
	return cmd
}

func statusToken(r backup.Result) string {
	switch r.Outcome {
	case backup.OutcomeUpToDate:
		return "up-to-date"
	case backup.OutcomeNew:
		return "new"
	case backup.OutcomeFastForwarded:
		return "ahead"
	case backup.OutcomeDiverged:
		return "diverged"
	case backup.OutcomeRegressed:
		return "regressed"
	case backup.OutcomeRetagged:
		return "retagged"
	case backup.OutcomeDeleted:
		return "delete-pending"
	case backup.OutcomeGone:
		return "deleted"
	case backup.OutcomeNeverSeen:
		return "absent"
	default:
		return "skipped"
	}
}

func statusHuman(r backup.Result) string {
	fetched := ""
	if r.Fetched {
		fetched = "fetched, "
	}
	switch r.Outcome {
	case backup.OutcomeUpToDate:
		return fetched + "up to date"
	case backup.OutcomeNew:
		return fetched + "not backed up yet (run will create " + r.Event + ")"
	case backup.OutcomeFastForwarded:
		return fetched + "ahead (run will fast-forward)"
	case backup.OutcomeDiverged:
		return fetched + "DIVERGED (run will start a new lineage; " + r.Frozen + " freezes)"
	case backup.OutcomeRegressed:
		return fetched + "regressed (run will journal the older tip)"
	case backup.OutcomeDeleted:
		return "DELETED (run will record " + r.Event + ")"
	case backup.OutcomeGone:
		return "DELETED (recorded as " + r.Event + ")"
	case backup.OutcomeNeverSeen:
		return "absent (never observed; nothing recorded)"
	default:
		return "SKIPPED: " + r.Err.Error()
	}
}

// activeCol names the lineage that is active on the backup right now — for
// pending changes that is not always the event the next run would write.
func activeCol(r backup.Result) string {
	switch r.Outcome {
	case backup.OutcomeDiverged, backup.OutcomeDeleted:
		return "active=" + r.Frozen
	case backup.OutcomeNew, backup.OutcomeNeverSeen, backup.OutcomeGone:
		return "-"
	}
	if r.Event == "" {
		return "-"
	}
	return "active=" + r.Event
}

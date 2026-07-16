package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

func newListCmd(o *options) *cobra.Command {
	var porcelain bool

	cmd := &cobra.Command{
		Use:   "list",
		Short: "Show protected refs, their backup remotes, triggers, and schedules",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			g := o.git()
			cfg, _, err := o.loadConfig(g)
			if err != nil {
				return err
			}
			o.warnStaleBackgroundFailure(g)
			if err := o.syncUnderLock(g, cfg); err != nil {
				return err
			}
			if porcelain {
				for _, p := range cfg.Refs {
					fmt.Fprintf(o.stdout, "%s\t%s\t%s\t%s\n",
						p.Path.Canonical(),
						strings.Join(p.Remotes, ","),
						strings.Join(p.Triggers, ","),
						p.Schedule)
				}
				for _, r := range cfg.TagBackupRemotes() {
					for _, source := range cfg.TagSources[r] {
						fmt.Fprintf(o.stdout, "tags\t%s\t%s\n", r, source)
					}
				}
				return nil
			}
			if len(cfg.Refs) == 0 {
				if !o.quiet {
					fmt.Fprintln(o.stdout, "nothing is protected yet; protect a branch with 'everref add <branch> --remote <backup>'")
				}
				return nil
			}
			w := tabwriter.NewWriter(o.stdout, 2, 8, 2, ' ', 0)
			fmt.Fprintln(w, "REF\tREMOTES\tTRIGGERS\tSCHEDULE")
			for _, p := range cfg.Refs {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
					p.Path.Display(),
					strings.Join(p.Remotes, ", "),
					dashIfEmpty(strings.Join(p.Triggers, ", ")),
					dashIfEmpty(p.Schedule))
			}
			for _, r := range cfg.TagBackupRemotes() {
				fmt.Fprintf(w, "tags (%s)\t%s\t-\t-\n", strings.Join(cfg.TagSources[r], ", "), r)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&porcelain, "porcelain", false, "stable tab-separated output for scripts")
	return cmd
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

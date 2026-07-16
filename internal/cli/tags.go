package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/daojyun/git-everref/internal/gitcfg"
	"github.com/daojyun/git-everref/internal/lockfile"
)

func newTagsCmd(o *options) *cobra.Command {
	var remote, source string

	cmd := &cobra.Command{
		Use:   "tags --remote <backup> <on|off> [--source <local|remote>]",
		Short: "Enable or disable a tag source for a backup remote",
		Long:  "Declares which tags are backed up to a backup remote: the repository's\nown tags (--source local, the default), or a fetch remote's tags bridged\nthrough this clone (design §2.1). Every run then records tag creations,\nmoves, and deletions in the same append-only event log branches use.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
				return usageErrorf("tags takes exactly one argument: on or off")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			g := o.git()
			cfg, _, err := o.loadConfig(g)
			if err != nil {
				return err
			}
			o.warnStaleBackgroundFailure(g)

			available, err := g.Remotes()
			if err != nil {
				return err
			}
			if !slicesContains(available, remote) {
				return usageErrorf("%q is not a configured git remote", remote)
			}
			on := args[0] == "on"
			if on && source != "local" && !slicesContains(available, source) {
				return usageErrorf("tag source %q is neither `local` nor a configured git remote", source)
			}

			gitDir, err := g.GitCommonDir()
			if err != nil {
				return err
			}
			return lockfile.WithLock(gitDir+"/everref/run.lock", func() error {
				if o.dryRun {
					verb := "would back up"
					if !on {
						verb = "would stop backing up"
					}
					fmt.Fprintf(o.stdout, "%s %s tags -> %s\n", verb, sourceLabel(source), remote)
					return nil
				}
				if on {
					if err := gitcfg.TagsOn(g, cfg, remote, source); err != nil {
						return err
					}
					if !o.quiet {
						fmt.Fprintf(o.stdout, "backing up %s tags -> %s\n", sourceLabel(source), remote)
					}
				} else {
					dropped := source
					if !cmd.Flags().Changed("source") {
						dropped = "" // off without --source drops every tag source
					}
					if err := gitcfg.TagsOff(g, cfg, remote, dropped); err != nil {
						return err
					}
					if !o.quiet {
						label := "all"
						if dropped != "" {
							label = sourceLabel(dropped)
						}
						fmt.Fprintf(o.stdout, "no longer backing up %s tags -> %s\n", label, remote)
					}
				}
				return o.reconcileNow(g, cfg)
			})
		},
	}
	cmd.Flags().StringVar(&remote, "remote", "", "the backup remote to configure")
	cmd.Flags().StringVar(&source, "source", "local", "tag source: local, or a fetch remote whose tags to bridge")
	_ = cmd.MarkFlagRequired("remote")
	return cmd
}

func sourceLabel(source string) string {
	if source == "local" {
		return "your own"
	}
	return source + "'s"
}

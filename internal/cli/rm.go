package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/daojyun/everref/internal/gitcfg"
	"github.com/daojyun/everref/internal/lockfile"
)

func newRmCmd(o *options) *cobra.Command {
	var remote string

	cmd := &cobra.Command{
		Use:   "rm [refs...]",
		Short: "Stop protecting refs, or drop one backup remote from them",
		Long:  "Removes protection from the named refs (default: the current branch).\nWith --remote, only that backup destination is dropped and the ref stays\nprotected on its remaining remotes. The backup remotes themselves keep\neverything ever recorded.",
		RunE: func(cmd *cobra.Command, args []string) error {
			g := o.git()
			cfg, res, err := o.loadConfig(g)
			if err != nil {
				return err
			}
			items, err := selectProtected(g, cfg, res, args, false)
			if err != nil {
				return err
			}
			for _, p := range items {
				if remote != "" && !slicesContains(p.Remotes, remote) {
					return usageErrorf("%s is not backed up to %q (its remotes: %v)", p.Path.Display(), remote, p.Remotes)
				}
			}
			gitDir, err := g.GitCommonDir()
			if err != nil {
				return err
			}
			return lockfile.WithLock(gitDir+"/everref/run.lock", func() error {
				for _, p := range items {
					if o.dryRun {
						fmt.Fprintf(o.stdout, "would stop protecting %s%s\n", p.Path.Display(), forRemote(remote))
						continue
					}
					if err := gitcfg.Unprotect(g, cfg, p.Path.Canonical(), remote); err != nil {
						return err
					}
					if !o.quiet {
						fmt.Fprintf(o.stdout, "no longer protecting %s%s\n", p.Path.Display(), forRemote(remote))
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&remote, "remote", "", "drop only this backup destination")
	return cmd
}

func forRemote(remote string) string {
	if remote == "" {
		return ""
	}
	return " on " + remote
}

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/daojyun/git-everref/internal/gitcfg"
	"github.com/daojyun/git-everref/internal/lockfile"
)

func newResetCmd(o *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reset",
		Short: "Remove all everref configuration from this repository",
		Long:  "Deletes every everref config entry, returning the repository to its\npre-everref state. Nothing on any backup remote is touched: everything\never recorded stays recorded (design §8.4).",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			g := o.git()
			if o.dryRun {
				var entries [][2]string
				for _, pattern := range []string{`^everref\.`, `^everref-remote\.`} {
					kvs, err := g.ConfigGetRegexp(pattern)
					if err != nil {
						return err
					}
					entries = append(entries, kvs...)
				}
				if len(entries) == 0 {
					fmt.Fprintln(o.stdout, "nothing to remove")
					return nil
				}
				for _, kv := range entries {
					fmt.Fprintf(o.stdout, "would remove %s\n", kv[0])
				}
				return nil
			}
			gitDir, err := g.GitCommonDir()
			if err != nil {
				return err
			}
			return lockfile.WithLock(gitDir+"/everref/run.lock", func() error {
				removed, err := gitcfg.ResetAll(g)
				if err != nil {
					return err
				}
				// With the config gone, reconciliation removes the
				// now-orphaned hook blocks and timer units (design §8.4).
				if err := o.reconcileNow(g, &gitcfg.Config{}); err != nil {
					return err
				}
				if o.quiet {
					return nil
				}
				if len(removed) == 0 {
					fmt.Fprintln(o.stdout, "nothing to remove")
					return nil
				}
				for _, s := range removed {
					fmt.Fprintf(o.stdout, "removed [%s]\n", s)
				}
				fmt.Fprintln(o.stdout, "backup remotes were not touched; everything recorded stays recorded")
				return nil
			})
		},
	}
	return cmd
}

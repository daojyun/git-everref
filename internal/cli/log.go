package cli

import (
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/daojyun/git-everref/internal/eventlog"
	"github.com/daojyun/git-everref/internal/refpath"
)

func newLogCmd(o *options) *cobra.Command {
	var porcelain bool
	var remotes []string

	cmd := &cobra.Command{
		Use:   "log <ref>",
		Short: "Show a ref's event history on its backup remotes",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usageErrorf("log takes exactly one ref")
			}
			return nil
		},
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
			var rp refpath.RefPath
			var sources []string
			if p, perr := resolveProtected(cfg, res, args[0]); perr == nil {
				rp, sources = p.Path, p.Remotes
			} else {
				var rerr error
				if rp, rerr = res.Resolve(args[0]); rerr != nil {
					return usageErrorf("%v", rerr)
				}
			}
			if len(remotes) > 0 {
				sources = remotes
			}
			if len(sources) == 0 {
				return usageErrorf("%s is not protected; name a backup remote to read with --remote", rp.Display())
			}

			w := tabwriter.NewWriter(o.stdout, 2, 8, 2, ' ', 0)
			for _, remote := range sources {
				refs, err := g.LsRemote(remote, rp.EventDir()+"/*", rp.JournalRef())
				if err != nil {
					return failuref("reading %s: %v", remote, err)
				}
				log := eventlog.ParseSnapshot(refs).Get(rp.Canonical())
				for _, ev := range log.Events {
					when := eventTime(ev.TS)
					if porcelain {
						fmt.Fprintf(o.stdout, "%s\t%s\t%d\t%s\t%s\n", remote, ev.Name, ev.TS, ev.OID, rp.Canonical())
						continue
					}
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", remote, ev.Name, when, shortOID(ev.OID))
				}
				if !porcelain && len(log.Events) == 0 && !o.quiet {
					fmt.Fprintf(o.stdout, "%s: no events recorded for %s\n", remote, rp.Display())
				}
			}
			if !porcelain {
				return w.Flush()
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&porcelain, "porcelain", false, "stable tab-separated output for scripts")
	cmd.Flags().StringArrayVar(&remotes, "remote", nil, "backup remote to read (default: the ref's configured remotes)")
	return cmd
}

// eventTime renders an event timestamp for human output: local time, like
// git log, so a time retyped from here into restore --at (which reads
// zone-less input as local) names the same moment. Porcelain output stays
// epoch-based.
func eventTime(ts int64) string {
	return time.Unix(ts, 0).Format(time.RFC3339)
}

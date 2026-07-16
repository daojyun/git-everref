package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/daojyun/everref/internal/gitcfg"
	"github.com/daojyun/everref/internal/lockfile"
	"github.com/daojyun/everref/internal/refpath"
)

func newAddCmd(o *options) *cobra.Command {
	var remotes, triggers []string
	var schedule string

	cmd := &cobra.Command{
		Use:   "add [refs...] --remote <backup>",
		Short: "Protect local or bridged branches",
		Long:  "Marks branches as protected so 'everref run' backs them up to the named\nbackup remotes. With no ref, the current branch is protected. A bridged\nref such as origin/main is fetched from its source remote before every\nbackup.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(triggers) > 0 || schedule != "" {
				return usageErrorf("--trigger and --schedule land in v0.2 with the hook/timer reconciler (docs/design.md §8); for now, drive backups with 'everref run'")
			}
			g := o.git()
			cfg, res, err := o.loadConfig(g)
			if err != nil {
				return err
			}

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
					return usageErrorf("%s is a tag; tag backup is configured per backup remote with the 'tags' command (planned — docs/design.md §7)", rp.Display())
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

			gitDir, err := g.GitCommonDir()
			if err != nil {
				return err
			}
			return lockfile.WithLock(gitDir+"/everref/run.lock", func() error {
				for _, rp := range paths {
					if o.dryRun {
						fmt.Fprintf(o.stdout, "would protect %s -> %s\n", rp.Display(), strings.Join(remotes, ", "))
						continue
					}
					if err := gitcfg.Protect(g, cfg, rp.Canonical(), remotes); err != nil {
						return err
					}
					if !o.quiet {
						fmt.Fprintf(o.stdout, "protecting %s -> %s\n", rp.Display(), strings.Join(remotes, ", "))
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringArrayVar(&remotes, "remote", nil, "backup remote to push to (repeatable)")
	cmd.Flags().StringArrayVar(&triggers, "trigger", nil, "git hook event that triggers a backup: post-commit | pre-push (v0.2)")
	cmd.Flags().StringVar(&schedule, "schedule", "", "systemd calendar cadence for this branch (v0.2)")
	_ = cmd.MarkFlagRequired("remote")
	return cmd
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

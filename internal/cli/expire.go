package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/daojyun/git-everref/internal/eventlog"
	"github.com/daojyun/git-everref/internal/gitx"
	"github.com/daojyun/git-everref/internal/lockfile"
	"github.com/daojyun/git-everref/internal/refpath"
)

func newExpireCmd(o *options) *cobra.Command {
	var before string

	cmd := &cobra.Command{
		Use:   "expire [branches...] [--before <time>]",
		Short: "Local housekeeping: delete fully-backed-up local branches, prune artifacts",
		Long: "Purely local cleanup (design §12): named local branches are deleted only\n" +
			"after a read-only check confirms their tips are recorded in the active\n" +
			"lineage on EVERY configured backup remote. Transient mirror refs are\n" +
			"pruned, and --before also prunes old background-run logs. Nothing on any\n" +
			"remote is ever deleted.",
		RunE: func(cmd *cobra.Command, args []string) error {
			var cutoff time.Time
			if before != "" {
				t, err := parseBefore(before)
				if err != nil {
					return usageErrorf("%v", err)
				}
				cutoff = t
			}
			g := o.git()
			cfg, res, err := o.loadConfig(g)
			if err != nil {
				return err
			}
			o.warnStaleBackgroundFailure(g)

			// Validate the branches before touching anything.
			type victim struct {
				rp  refpath.RefPath
				tip string
			}
			var victims []victim
			checkedOut, err := g.WorktreeBranches()
			if err != nil {
				return err
			}
			for _, a := range args {
				rp, err := res.Resolve(a)
				if err != nil {
					return usageErrorf("%v", err)
				}
				if rp.Remote != "" || rp.Kind != refpath.Branch {
					return usageErrorf("expire acts on local branches only; %s belongs to its source", rp.Display())
				}
				// Match git's own branch -d protection, which update-ref
				// would silently bypass: never delete a branch any
				// worktree has checked out.
				if checkedOut[rp.SourceRef()] {
					return usageErrorf("%q is checked out in a worktree; expire will not delete it", rp.Name)
				}
				tip, exists, err := g.RevParse(rp.SourceRef())
				if err != nil {
					return err
				}
				if !exists {
					return usageErrorf("no local branch %q", rp.Name)
				}
				p := cfg.Get(rp.Canonical())
				if p == nil || len(p.Remotes) == 0 {
					return failuref("%s is not protected by any backup remote; expire refuses to delete what nothing guarantees", rp.Display())
				}
				// The safety check: the tip must be contained in the
				// active lineage on every configured remote (design §12).
				for _, remote := range p.Remotes {
					refs, err := g.LsRemote(remote, rp.EventDir()+"/*")
					if err != nil {
						return failuref("cannot verify %s on %q: %v (expire refuses when it cannot check)", rp.Display(), remote, err)
					}
					log := eventlog.ParseSnapshot(refs).Get(rp.Canonical())
					active := log.Active()
					if active == nil {
						return failuref("%s has no active lineage on %q; run 'everref run %s' first", rp.Display(), remote, rp.Name)
					}
					contained := tip == active.OID
					if !contained {
						if err := ensureBackupObject(g, remote, rp, active); err != nil {
							return failuref("%v", err)
						}
						contained, err = g.IsAncestor(tip, active.OID)
						if err != nil {
							return err
						}
					}
					if !contained {
						return failuref("%s's tip %.7s is not recorded on %q (active lineage %s is at %.7s); run 'everref run %s' first",
							rp.Display(), tip, remote, active.Name, active.OID, rp.Name)
					}
				}
				victims = append(victims, victim{rp, tip})
			}

			gitDir, err := g.GitCommonDir()
			if err != nil {
				return err
			}
			return lockfile.WithLock(gitDir+"/everref/run.lock", func() error {
				for _, v := range victims {
					if o.dryRun {
						fmt.Fprintf(o.stdout, "would delete local branch %s (tip %.7s is on every backup remote)\n", v.rp.Name, v.tip)
						continue
					}
					// Guarded delete: only the tip that passed the safety
					// check may be deleted. A branch that moved in between
					// makes git refuse atomically — no verify-then-delete
					// window.
					if err := g.DeleteRefGuarded(v.rp.SourceRef(), v.tip); err != nil {
						return failuref("%s moved after verification and was not deleted; re-run expire (%v)", v.rp.Name, err)
					}
					if !o.quiet {
						fmt.Fprintf(o.stdout, "deleted local branch %s (tip %.7s is on every backup remote)\n", v.rp.Name, v.tip)
					}
				}

				// Transient mirror refs are always safe to drop: every run
				// refreshes what it needs (design §3).
				mirrors, err := g.ForEachRef("refs/everref/mirror")
				if err != nil {
					return err
				}
				for ref := range mirrors {
					if o.dryRun {
						fmt.Fprintf(o.stdout, "would prune %s\n", ref)
						continue
					}
					if err := g.DeleteRef(ref); err != nil {
						return err
					}
				}
				if len(mirrors) > 0 && !o.quiet && !o.dryRun {
					fmt.Fprintf(o.stdout, "pruned %d transient mirror ref(s)\n", len(mirrors))
				}

				if before == "" {
					return nil
				}
				logDir := filepath.Join(gitDir, "everref", "logs")
				entries, err := os.ReadDir(logDir)
				if os.IsNotExist(err) {
					return nil
				}
				if err != nil {
					return err
				}
				pruned := 0
				for _, e := range entries {
					info, err := e.Info()
					if err != nil || !info.ModTime().Before(cutoff) {
						continue
					}
					if o.dryRun {
						fmt.Fprintf(o.stdout, "would prune %s\n", filepath.Join(logDir, e.Name()))
						continue
					}
					if err := os.Remove(filepath.Join(logDir, e.Name())); err == nil {
						pruned++
					}
				}
				if pruned > 0 && !o.quiet {
					fmt.Fprintf(o.stdout, "pruned %d old background log(s)\n", pruned)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&before, "before", "", "also prune background logs older than this ('6 months ago', a date, or unix seconds)")
	return cmd
}

// ensureBackupObject fetches a backup remote's lineage tip into the mirror
// namespace so the containment check can run locally.
func ensureBackupObject(g *gitx.Git, remote string, rp refpath.RefPath, active *eventlog.Event) error {
	if g.HasObject(active.OID) {
		return nil
	}
	ref := rp.EventRef(active.Name)
	if err := g.Fetch(remote, "+"+ref+":"+refpath.MirrorRef(remote, ref)); err != nil {
		return fmt.Errorf("cannot fetch %s from %q for the safety check: %w", active.Name, remote, err)
	}
	return nil
}

// parseBefore accepts everything parseAt does, plus the relative forms an
// operator naturally types: "<n> hours|days|weeks|months|years ago".
func parseBefore(s string) (time.Time, error) {
	if t, err := parseAt(s); err == nil {
		return t, nil
	}
	var n int
	var unit string
	if _, err := fmt.Sscanf(s, "%d %s ago", &n, &unit); err == nil && n >= 0 {
		now := time.Now()
		switch strings.TrimSuffix(unit, "s") {
		case "hour":
			return now.Add(-time.Duration(n) * time.Hour), nil
		case "day":
			return now.AddDate(0, 0, -n), nil
		case "week":
			return now.AddDate(0, 0, -7*n), nil
		case "month":
			return now.AddDate(0, -n, 0), nil
		case "year":
			return now.AddDate(-n, 0, 0), nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse time %q; use a date, unix seconds, or '<n> days|weeks|months|years ago'", s)
}

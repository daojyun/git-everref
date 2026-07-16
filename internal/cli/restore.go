package cli

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/daojyun/git-everref/internal/lockfile"
	"github.com/daojyun/git-everref/internal/restore"
)

func newRestoreCmd(o *options) *cobra.Command {
	var at, remote string
	var branches, tags, includeDeleted bool

	cmd := &cobra.Command{
		Use:   "restore [--at <time>] [--remote <name>]",
		Short: "Recreate branches and tags from the backup's event log",
		Long: "Recreates every currently-active ref at its lineage's tip, or — with\n" +
			"--at — the state as of a past moment, replayed from the journal. With\n" +
			"several backup remotes their logs are reconciled first; a genuine\n" +
			"conflict aborts before anything is written (exit 3). Restore never\n" +
			"overwrites an existing ref and never pushes to any remote.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				return usageErrorf("restore takes no arguments; use --branches/--tags to limit scope")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if branches && tags {
				return usageErrorf("--branches and --tags exclude each other; omit both for everything")
			}
			opt := restore.Options{
				Branches:       branches,
				Tags:           tags,
				IncludeDeleted: includeDeleted,
				DryRun:         o.dryRun,
			}
			if at != "" {
				t, err := parseAt(at)
				if err != nil {
					return usageErrorf("%v", err)
				}
				opt.At, opt.HasAt = t, true
			}

			g := o.git()
			available, err := g.Remotes()
			if err != nil {
				return err
			}
			var remotes []string
			if remote != "" {
				if !slicesContains(available, remote) {
					return usageErrorf("%q is not a configured git remote", remote)
				}
				remotes = []string{remote}
			} else {
				cfg, _, err := o.loadConfig(g)
				if err != nil {
					return err
				}
				seen := map[string]bool{}
				for _, p := range cfg.Refs {
					for _, r := range p.Remotes {
						if !seen[r] {
							seen[r] = true
							remotes = append(remotes, r)
						}
					}
				}
				sort.Strings(remotes)
				if len(remotes) == 0 {
					return usageErrorf("no everref configuration here; name the backup remote to read with --remote <name>")
				}
			}

			r := &restore.Restorer{G: g, Remotes: remotes, Opt: opt}
			var items []restore.Item
			var conflicts []restore.Conflict
			run := func() error {
				items, conflicts, err = r.Run()
				return err
			}
			if o.dryRun {
				err = run()
			} else {
				gitDir, derr := g.GitCommonDir()
				if derr != nil {
					return derr
				}
				err = lockfile.WithLock(gitDir+"/everref/run.lock", run)
			}
			if err != nil {
				return err
			}

			if len(conflicts) > 0 {
				for _, c := range conflicts {
					fmt.Fprintf(o.stderr, "error: backup remotes disagree for '%s'\n", c.Canonical)
					for _, v := range c.Views {
						fmt.Fprintf(o.stderr, "  %s:  %s -> %.7s\n", v.Remote, v.Event, v.OID)
					}
				}
				fmt.Fprintln(o.stderr, "hint: inspect the disagreeing remotes, then choose one with 'everref restore --remote <name>'")
				return codedError{"backup remotes conflict; nothing was restored", 3}
			}

			failed := 0
			for _, it := range items {
				printRestoreItem(o, it)
				if it.Status == restore.StatusFailed {
					failed++
				}
			}
			if failed > 0 {
				return failuref("%d ref(s) could not be restored", failed)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&at, "at", "", "reconstruct the state as of this time (RFC3339, '2006-01-02 15:04[:05]', '2006-01-02', or unix seconds with or without a leading @; forms without a zone are local time, matching 'log' output)")
	cmd.Flags().StringVar(&remote, "remote", "", "restore from this backup remote only")
	cmd.Flags().BoolVar(&branches, "branches", false, "restore branches only")
	cmd.Flags().BoolVar(&tags, "tags", false, "restore tags only")
	cmd.Flags().BoolVar(&includeDeleted, "include-deleted", false, "also materialise refs whose latest event is a deletion")
	return cmd
}

func printRestoreItem(o *options, it restore.Item) {
	switch it.Status {
	case restore.StatusRestored:
		verb := "restored"
		if it.Planned {
			verb = "would restore"
		}
		note := ""
		if it.Note != "" {
			note = "  (" + it.Note + ")"
		}
		fmt.Fprintf(o.stdout, "%-13s %-34s %.7s  [%s from %s]%s\n", verb, it.Target, it.Tip, it.Lineage, it.From, note)
	case restore.StatusInPlace:
		if !o.quiet {
			fmt.Fprintf(o.stdout, "%-13s %-34s %.7s\n", "in place", it.Target, it.Tip)
		}
	case restore.StatusSkipped:
		fmt.Fprintf(o.stderr, "warning: %s skipped: %s\n", it.Target, it.Note)
	case restore.StatusFailed:
		fmt.Fprintf(o.stderr, "error: %s: %s\n", it.Target, it.Note)
	}
}

// parseAt accepts the formats the --at flag documents. Layouts without a
// zone are read in local time, matching what a person means by
// "2026-07-01 09:00".
func parseAt(s string) (time.Time, error) {
	digits := strings.TrimPrefix(s, "@")
	if n, err := strconv.ParseInt(digits, 10, 64); err == nil {
		return time.Unix(n, 0), nil
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse time %q; use RFC3339, '2006-01-02 15:04[:05]', '2006-01-02', or @<unix-seconds>", s)
}

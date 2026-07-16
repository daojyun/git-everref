// Package cli wires everref's commands together. Commands follow git's
// conventions (design §9): the default target is the current branch, global
// flags mirror git's, human output goes to stdout, diagnostics to stderr,
// and exit codes are stable: 0 success, 1 at least one ref failed or was
// skipped, 2 usage or configuration error.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/daojyun/everref/internal/gitcfg"
	"github.com/daojyun/everref/internal/gitx"
	"github.com/daojyun/everref/internal/refpath"
)

// codedError carries the process exit code alongside the message.
type codedError struct {
	msg  string
	code int
}

func (e codedError) Error() string { return e.msg }
func (e codedError) ExitCode() int { return e.code }

func usageErrorf(format string, a ...any) error {
	return codedError{fmt.Sprintf(format, a...), 2}
}

func failuref(format string, a ...any) error {
	return codedError{fmt.Sprintf(format, a...), 1}
}

type options struct {
	chdir     string
	overrides []string
	dryRun    bool
	quiet     bool
	verbose   bool
	stdout    io.Writer
	stderr    io.Writer
}

func (o *options) git() *gitx.Git {
	g := gitx.New(o.chdir, o.overrides)
	if o.verbose {
		g.Trace = func(args []string) {
			fmt.Fprintln(o.stderr, "+ git "+strings.Join(args, " "))
		}
	}
	return g
}

func (o *options) resolver(g *gitx.Git) (refpath.Resolver, error) {
	remotes, err := g.Remotes()
	if err != nil {
		return refpath.Resolver{}, err
	}
	return refpath.Resolver{
		LocalBranchExists: func(name string) (bool, error) {
			_, ok, err := g.RevParse("refs/heads/" + name)
			return ok, err
		},
		RemoteNames: remotes,
	}, nil
}

func (o *options) loadConfig(g *gitx.Git) (*gitcfg.Config, refpath.Resolver, error) {
	res, err := o.resolver(g)
	if err != nil {
		return nil, refpath.Resolver{}, err
	}
	cfg, err := gitcfg.Load(g, res.Resolve)
	if err != nil {
		return nil, res, usageErrorf("%v", err)
	}
	return cfg, res, nil
}

// selectProtected picks the refs a command acts on: explicit args, --all, or
// the current branch, exactly as git would.
func selectProtected(g *gitx.Git, cfg *gitcfg.Config, res refpath.Resolver, args []string, all bool) ([]*gitcfg.Protected, error) {
	if all {
		if len(cfg.Refs) == 0 {
			return nil, usageErrorf("nothing is protected yet; protect a branch with 'everref add <branch> --remote <backup>'")
		}
		return cfg.Refs, nil
	}
	if len(args) > 0 {
		var out []*gitcfg.Protected
		seen := map[string]bool{}
		for _, a := range args {
			p, err := resolveProtected(cfg, res, a)
			if err != nil {
				return nil, err
			}
			if seen[p.Path.Canonical()] {
				continue
			}
			seen[p.Path.Canonical()] = true
			out = append(out, p)
		}
		return out, nil
	}
	name, ok, err := g.CurrentBranch()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, usageErrorf("HEAD is detached; name a branch explicitly")
	}
	p := cfg.Get("heads/" + name)
	if p == nil {
		return nil, usageErrorf("current branch %q is not protected; protect it with 'everref add --remote <backup>'", name)
	}
	return []*gitcfg.Protected{p}, nil
}

// resolveProtected matches an argument against the protected set first, so a
// ref stays addressable after its branch is deleted — recording the deletion
// is exactly what a run must still be able to do. Unprotected names fall back
// to ordinary resolution for a helpful error.
func resolveProtected(cfg *gitcfg.Config, res refpath.Resolver, arg string) (*gitcfg.Protected, error) {
	canonical := strings.TrimPrefix(arg, "refs/")
	var matches []*gitcfg.Protected
	for _, p := range cfg.Refs {
		if p.Path.Canonical() == canonical || p.Path.Display() == arg {
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		rp, err := res.Resolve(arg)
		if err != nil {
			return nil, usageErrorf("%v", err)
		}
		if p := cfg.Get(rp.Canonical()); p != nil {
			return p, nil
		}
		return nil, usageErrorf("%s is not protected; protect it with 'everref add %s --remote <backup>'", rp.Display(), arg)
	default:
		var forms []string
		for _, p := range matches {
			forms = append(forms, p.Path.Canonical())
		}
		return nil, usageErrorf("%q matches several protected refs (%s); use the canonical form", arg, strings.Join(forms, ", "))
	}
}

func shortOID(oid string) string {
	if len(oid) > 7 {
		return oid[:7]
	}
	return oid
}

// Execute runs the CLI and returns the process exit code.
func Execute(version string) int {
	o := &options{stdout: os.Stdout, stderr: os.Stderr}

	root := &cobra.Command{
		Use:           "everref",
		Short:         "Append-only backup of git branches and tags to backup remotes",
		Long:          "everref copies selected branches and tags to one or more backup remotes\nas an append-only event log: the backup only ever grows, and the state at\nany past moment can be reconstructed from it.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	pf := root.PersistentFlags()
	pf.StringVarP(&o.chdir, "directory", "C", "", "run as if started in <path>, like git -C")
	pf.StringArrayVarP(&o.overrides, "config-override", "c", nil, "pass -c <key>=<value> to every git invocation")
	pf.BoolVar(&o.dryRun, "dry-run", false, "report what would be done without writing anything")
	pf.BoolVarP(&o.quiet, "quiet", "q", false, "suppress non-error output")
	pf.BoolVarP(&o.verbose, "verbose", "v", false, "print every git command executed")

	root.AddCommand(
		newAddCmd(o),
		newRmCmd(o),
		newListCmd(o),
		newRunCmd(o),
		newStatusCmd(o),
		newLogCmd(o),
		newRestoreCmd(o),
		newResetCmd(o),
	)
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return usageErrorf("%v (see 'everref %s --help')", err, cmd.Name())
	})

	if err := root.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "everref: %v\n", err)
		var coded interface{ ExitCode() int }
		if errors.As(err, &coded) {
			return coded.ExitCode()
		}
		if isCobraUsageError(err) {
			return 2
		}
		return 1
	}
	return 0
}

// isCobraUsageError recognises the errors cobra itself produces for bad
// invocations, which must exit 2 like every other usage error (design §9).
func isCobraUsageError(err error) bool {
	msg := err.Error()
	return strings.HasPrefix(msg, "unknown command") ||
		strings.Contains(msg, "required flag(s)") ||
		strings.HasPrefix(msg, "accepts ")
}

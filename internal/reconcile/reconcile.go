// Package reconcile keeps the derived trigger artifacts — hook blocks in
// the repository's hooks directory and systemd user units — in sync with
// the declarative config (design §8). The desired artifact set is a pure
// function of config; reconciliation is a set difference, idempotent, and
// runs at the start of every everref invocation, so drift repairs itself.
package reconcile

import (
	"fmt"
	"sort"

	"github.com/daojyun/git-everref/internal/gitcfg"
	"github.com/daojyun/git-everref/internal/gitx"
)

// Desired is the artifact set a config calls for.
type Desired struct {
	HookEvents []string // hook files that need a managed block
	Schedules  []string // distinct calendar expressions needing a timer
}

// Desire computes the desired artifacts from config alone. Each ref kind
// has its own meaningful event set — local hooks for local branches,
// reference-transaction for bridged ones (design §2.1, §8.1) — and a
// trigger outside it is ignored rather than materialised.
func Desire(cfg *gitcfg.Config) Desired {
	events := map[string]bool{}
	schedules := map[string]bool{}
	for _, p := range cfg.Refs {
		meaningful := gitcfg.TriggersFor(p.Path)
		for _, t := range p.Triggers {
			for _, m := range meaningful {
				if t == m {
					events[t] = true
				}
			}
		}
		if p.Schedule != "" {
			schedules[p.Schedule] = true
		}
	}
	return Desired{HookEvents: sortedKeys(events), Schedules: sortedKeys(schedules)}
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Options control one reconciliation pass.
type Options struct {
	DryRun bool
	// Exe is the everref binary the artifacts invoke; usually the path
	// the process was invoked through (see cli.invokedExe). Fixed
	// content otherwise — nothing from config values is ever embedded
	// beyond the validated calendar expression.
	Exe string
	// Report receives one line per change made (or planned, in dry-run).
	Report func(format string, a ...any)
}

func (o Options) report(format string, a ...any) {
	if o.Report != nil {
		o.Report(format, a...)
	}
}

// Sync repairs any drift between config and the derived artifacts.
func Sync(g *gitx.Git, cfg *gitcfg.Config, opt Options) error {
	des := Desire(cfg)
	if err := syncHooks(g, des.HookEvents, opt); err != nil {
		return fmt.Errorf("reconciling hooks: %w", err)
	}
	if err := syncUnits(g, des.Schedules, opt); err != nil {
		return fmt.Errorf("reconciling timers: %w", err)
	}
	return nil
}

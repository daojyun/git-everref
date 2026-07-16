// Package gitcfg reads and writes everref's declarative configuration, which
// lives entirely in git's own config (design §7): [everref "<canonical>"]
// sections for protected refs and [everref-remote "<name>"] sections for
// per-backup-remote settings.
package gitcfg

import (
	"fmt"
	"sort"
	"strings"

	"github.com/daojyun/git-everref/internal/gitx"
	"github.com/daojyun/git-everref/internal/refpath"
)

// Protected is one protected ref and its declarations.
type Protected struct {
	Path     refpath.RefPath
	Remotes  []string // backup destinations; non-empty means protected
	Triggers []string // a subset of TriggersFor(Path)
	Schedule string   // systemd calendar expression
}

// TriggersFor returns the hook events meaningful for a ref path (design
// §8.1): a local branch is driven by local git activity (post-commit,
// pre-push); a bridged branch by git recording a fetched tip in its
// remote-tracking ref (reference-transaction, git ≥ 2.28). Tags carry no
// triggers — their backup is per remote, and no hook marks tag activity.
func TriggersFor(p refpath.RefPath) []string {
	switch {
	case p.Kind == refpath.Tag:
		return nil
	case p.Remote == "":
		return []string{"post-commit", "pre-push"}
	default:
		return []string{"reference-transaction"}
	}
}

// Config is the parsed everref configuration of one repository.
type Config struct {
	Refs []*Protected // sorted by canonical path
	// TagSources maps a backup remote to the tag sources backed up to it:
	// "local" for the repository's own tags, or a fetch remote's name to
	// bridge that remote's tags (design §7).
	TagSources map[string][]string
}

// TagBackupRemotes returns the backup remotes with tag sources, sorted.
func (c *Config) TagBackupRemotes() []string {
	var out []string
	for r := range c.TagSources {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// Get returns the entry for a canonical path, or nil.
func (c *Config) Get(canonical string) *Protected {
	for _, p := range c.Refs {
		if p.Path.Canonical() == canonical {
			return p
		}
	}
	return nil
}

// Parse builds a Config from raw `everref.<sub>.<field> value` pairs.
// Subsections may be written in short form; resolve turns a short name into
// a canonical path. Two spellings of the same ref are rejected rather than
// merged silently (design §7).
func Parse(entries [][2]string, resolve func(sub string) (refpath.RefPath, error)) (*Config, error) {
	type acc struct {
		p        *Protected
		spelling string
	}
	byCanonical := make(map[string]*acc)

	tagSources := map[string][]string{}
	for _, kv := range entries {
		key, value := kv[0], kv[1]
		if rest, ok := strings.CutPrefix(key, "everref-remote."); ok {
			i := strings.LastIndex(rest, ".")
			if i <= 0 || rest[i+1:] != "tags" {
				return nil, fmt.Errorf("config key %q: everref-remote sections carry only a repeatable `tags` key", key)
			}
			if value == "" {
				return nil, fmt.Errorf("[everref-remote %q] has an empty tags value; use `local` or a fetch remote's name", rest[:i])
			}
			backup := rest[:i]
			if !contains(tagSources[backup], value) {
				tagSources[backup] = append(tagSources[backup], value)
			}
			continue
		}
		rest, ok := strings.CutPrefix(key, "everref.")
		if !ok {
			continue
		}
		i := strings.LastIndex(rest, ".")
		if i <= 0 || i == len(rest)-1 {
			return nil, fmt.Errorf("malformed config key %q", key)
		}
		sub, field := rest[:i], rest[i+1:]

		rp, err := refpath.Parse(sub)
		if err != nil {
			if resolve == nil {
				return nil, fmt.Errorf("config section [everref %q]: %v", sub, err)
			}
			rp, err = resolve(sub)
			if err != nil {
				return nil, fmt.Errorf("config section [everref %q]: %v", sub, err)
			}
		}
		canonical := rp.Canonical()
		a, seen := byCanonical[canonical]
		if !seen {
			a = &acc{p: &Protected{Path: rp}, spelling: sub}
			byCanonical[canonical] = a
		} else if a.spelling != sub {
			return nil, fmt.Errorf("config names the same ref two ways: [everref %q] and [everref %q]; keep one", a.spelling, sub)
		}

		switch field {
		case "remote":
			if value == "" {
				return nil, fmt.Errorf("[everref %q] has an empty remote; name a configured git remote", sub)
			}
			if !contains(a.p.Remotes, value) {
				a.p.Remotes = append(a.p.Remotes, value)
			}
		case "trigger":
			allowed := TriggersFor(a.p.Path)
			if !contains(allowed, value) {
				if len(allowed) == 0 {
					return nil, fmt.Errorf("[everref %q] trigger = %q: tags carry no hook triggers", sub, value)
				}
				return nil, fmt.Errorf("[everref %q] trigger = %q: this ref accepts %s", sub, value, strings.Join(allowed, " and "))
			}
			if !contains(a.p.Triggers, value) {
				a.p.Triggers = append(a.p.Triggers, value)
			}
		case "schedule":
			if value == "" {
				return nil, fmt.Errorf("[everref %q] has an empty schedule", sub)
			}
			if a.p.Schedule != "" && a.p.Schedule != value {
				return nil, fmt.Errorf("[everref %q] declares two schedules (%q and %q); a ref carries one cadence", sub, a.p.Schedule, value)
			}
			a.p.Schedule = value
		default:
			return nil, fmt.Errorf("[everref %q] has unknown key %q", sub, field)
		}
	}

	cfg := &Config{TagSources: tagSources}
	for _, a := range byCanonical {
		cfg.Refs = append(cfg.Refs, a.p)
	}
	sort.Slice(cfg.Refs, func(i, j int) bool {
		return cfg.Refs[i].Path.Canonical() < cfg.Refs[j].Path.Canonical()
	})
	return cfg, nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// Load reads and parses the repository's everref config through git.
func Load(g *gitx.Git, resolve func(sub string) (refpath.RefPath, error)) (*Config, error) {
	entries, err := g.ConfigGetRegexp(`^everref\.`)
	if err != nil {
		return nil, err
	}
	remoteEntries, err := g.ConfigGetRegexp(`^everref-remote\.`)
	if err != nil {
		return nil, err
	}
	return Parse(append(entries, remoteEntries...), resolve)
}

// TagsOn adds a tag source to a backup remote's config.
func TagsOn(g *gitx.Git, cfg *Config, backup, source string) error {
	if contains(cfg.TagSources[backup], source) {
		return nil
	}
	return g.ConfigAdd("everref-remote."+backup+".tags", source)
}

// TagsOff drops one tag source (or, with source empty, all of them) from a
// backup remote's config.
func TagsOff(g *gitx.Git, cfg *Config, backup, source string) error {
	if source == "" {
		return g.ConfigRemoveSection("everref-remote." + backup)
	}
	if err := g.ConfigUnsetValue("everref-remote."+backup+".tags", source); err != nil {
		return err
	}
	remaining := 0
	for _, s := range cfg.TagSources[backup] {
		if s != source {
			remaining++
		}
	}
	if remaining == 0 {
		return g.ConfigRemoveSection("everref-remote." + backup)
	}
	return nil
}

func key(canonical, field string) string {
	return "everref." + canonical + "." + field
}

// Protect adds backup remotes to a ref's section, creating it as needed;
// existing values are kept, duplicates skipped.
func Protect(g *gitx.Git, cfg *Config, canonical string, remotes []string) error {
	existing := cfg.Get(canonical)
	for _, r := range remotes {
		if existing != nil && contains(existing.Remotes, r) {
			continue
		}
		if err := g.ConfigAdd(key(canonical, "remote"), r); err != nil {
			return err
		}
	}
	return nil
}

// AddTriggers appends hook events not already declared for the ref.
func AddTriggers(g *gitx.Git, cfg *Config, canonical string, triggers []string) error {
	existing := cfg.Get(canonical)
	for _, t := range triggers {
		if existing != nil && contains(existing.Triggers, t) {
			continue
		}
		if err := g.ConfigAdd(key(canonical, "trigger"), t); err != nil {
			return err
		}
	}
	return nil
}

// SetSchedule declares the ref's cadence, replacing any previous one — each
// ref carries exactly one (design §7).
func SetSchedule(g *gitx.Git, canonical, expr string) error {
	return g.ConfigSet(key(canonical, "schedule"), expr)
}

// DropTrigger removes one hook event from the ref.
func DropTrigger(g *gitx.Git, canonical, trigger string) error {
	return g.ConfigUnsetValue(key(canonical, "trigger"), trigger)
}

// DropSchedule removes the ref's cadence.
func DropSchedule(g *gitx.Git, canonical string) error {
	return g.ConfigUnsetKey(key(canonical, "schedule"))
}

// Unprotect removes one remote from a ref (dropping the section when no
// destination remains), or the whole section when remote is empty.
func Unprotect(g *gitx.Git, cfg *Config, canonical, remote string) error {
	if remote == "" {
		return g.ConfigRemoveSection("everref." + canonical)
	}
	if err := g.ConfigUnsetValue(key(canonical, "remote"), remote); err != nil {
		return err
	}
	p := cfg.Get(canonical)
	remaining := 0
	for _, r := range p.Remotes {
		if r != remote {
			remaining++
		}
	}
	if remaining == 0 {
		return g.ConfigRemoveSection("everref." + canonical)
	}
	return nil
}

// ResetAll deletes every everref and everref-remote config section
// (design §8.4).
func ResetAll(g *gitx.Git) (removed []string, err error) {
	for _, pattern := range []string{`^everref\.`, `^everref-remote\.`} {
		entries, err := g.ConfigGetRegexp(pattern)
		if err != nil {
			return removed, err
		}
		seen := map[string]bool{}
		for _, kv := range entries {
			k := kv[0]
			i := strings.LastIndex(k, ".")
			section := k[:i]
			if seen[section] {
				continue
			}
			seen[section] = true
			if err := g.ConfigRemoveSection(section); err != nil {
				return removed, err
			}
			removed = append(removed, section)
		}
	}
	sort.Strings(removed)
	return removed, nil
}

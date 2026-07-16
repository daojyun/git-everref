// Package refpath models the canonical ref paths everref uses everywhere:
// in git config section names, in the event log on a backup remote, and on
// the command line. A canonical path is one of
//
//	heads/<branch>                 a local branch
//	tags/<tag>                     a local tag
//	remotes/<remote>/<branch>      a branch bridged from a fetch remote
//	remotes/<remote>/tags/<tag>    a tag bridged from a fetch remote
//
// The same path names the ref's event directory on a backup remote, so the
// mapping between source ref and backup entries is mechanical in both
// directions.
package refpath

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Kind distinguishes branches from tags.
type Kind int

const (
	Branch Kind = iota
	Tag
)

// RefPath identifies one protected ref. Remote is empty for a local ref and
// otherwise names the source remote the ref is bridged from.
type RefPath struct {
	Remote string
	Kind   Kind
	Name   string
}

var eventNameRE = regexp.MustCompile(`^(created|deleted)_([0-9]+)$`)

// IsReservedComponent reports whether a single path component would collide
// with the entry names everref itself writes inside a ref's log directory.
func IsReservedComponent(c string) bool {
	return c == "journal" || eventNameRE.MatchString(c)
}

// CheckName rejects ref names containing a reserved component: the backup's
// own log entries would nest under such a name (design §5).
func CheckName(name string) error {
	for _, c := range strings.Split(name, "/") {
		if IsReservedComponent(c) {
			return fmt.Errorf("%q contains the reserved component %q: the backup's own log entries would nest under it", name, c)
		}
	}
	return nil
}

// Parse reads a canonical ref path.
func Parse(canonical string) (RefPath, error) {
	bad := func(why string) (RefPath, error) {
		return RefPath{}, fmt.Errorf("%q is not a canonical ref path (%s); want heads/<branch>, tags/<tag>, remotes/<remote>/<branch>, or remotes/<remote>/tags/<tag>", canonical, why)
	}
	parts := strings.Split(canonical, "/")
	for _, p := range parts {
		if p == "" {
			return bad("empty path component")
		}
	}
	switch parts[0] {
	case "heads":
		if len(parts) < 2 {
			return bad("missing branch name")
		}
		return RefPath{Kind: Branch, Name: strings.Join(parts[1:], "/")}, nil
	case "tags":
		if len(parts) < 2 {
			return bad("missing tag name")
		}
		return RefPath{Kind: Tag, Name: strings.Join(parts[1:], "/")}, nil
	case "remotes":
		if len(parts) < 3 {
			return bad("missing remote or ref name")
		}
		remote, rest := parts[1], parts[2:]
		if rest[0] == "tags" {
			if len(rest) < 2 {
				return bad("missing tag name")
			}
			return RefPath{Remote: remote, Kind: Tag, Name: strings.Join(rest[1:], "/")}, nil
		}
		return RefPath{Remote: remote, Kind: Branch, Name: strings.Join(rest, "/")}, nil
	default:
		return bad("unknown namespace " + strconv.Quote(parts[0]))
	}
}

// Canonical returns the canonical path; it is the inverse of Parse.
func (r RefPath) Canonical() string {
	switch {
	case r.Remote == "" && r.Kind == Branch:
		return "heads/" + r.Name
	case r.Remote == "" && r.Kind == Tag:
		return "tags/" + r.Name
	case r.Kind == Branch:
		return "remotes/" + r.Remote + "/" + r.Name
	default:
		return "remotes/" + r.Remote + "/tags/" + r.Name
	}
}

// Display returns the short form a user would type: `main`, `origin/main`,
// or a tag name.
func (r RefPath) Display() string {
	if r.Remote != "" {
		if r.Kind == Tag {
			return r.Remote + "/tags/" + r.Name
		}
		return r.Remote + "/" + r.Name
	}
	return r.Name
}

// SourceRef is the fully qualified local ref the source tip is read from.
// For a bridged tag this is the transient mirror ref (design §2.1), never
// the repository's own refs/tags/.
func (r RefPath) SourceRef() string {
	switch {
	case r.Remote == "" && r.Kind == Branch:
		return "refs/heads/" + r.Name
	case r.Remote == "" && r.Kind == Tag:
		return "refs/tags/" + r.Name
	case r.Kind == Branch:
		return "refs/remotes/" + r.Remote + "/" + r.Name
	default:
		return "refs/everref/mirror/" + r.Remote + "/tags/" + r.Name
	}
}

// RemoteAdvertisedRef is the ref name the source remote advertises for a
// bridged ref; empty for local refs.
func (r RefPath) RemoteAdvertisedRef() string {
	if r.Remote == "" {
		return ""
	}
	if r.Kind == Tag {
		return "refs/tags/" + r.Name
	}
	return "refs/heads/" + r.Name
}

// EventDir is the directory on a backup remote holding this ref's event log
// (design §5). Branch logs live under refs/heads/, tag logs under refs/tags/.
func (r RefPath) EventDir() string {
	root := "refs/heads/everref/"
	if r.Kind == Tag {
		root = "refs/tags/everref/"
	}
	return root + r.Canonical()
}

// EventRef names one event inside the ref's event directory.
func (r RefPath) EventRef(eventName string) string {
	return r.EventDir() + "/" + eventName
}

// JournalRef is the ref holding this ref's journal (design §5.3). Journals
// always live under refs/heads/: git refuses in-place updates of existing
// refs under refs/tags/, and a journal must fast-forward on every append.
func (r RefPath) JournalRef() string {
	return "refs/heads/everref/journal/" + r.Canonical() + "/journal"
}

// FormatEvent builds an event ref component such as created_1752566400.
func FormatEvent(action string, ts int64) string {
	return action + "_" + strconv.FormatInt(ts, 10)
}

// ParseEvent splits an event ref component into action and timestamp.
func ParseEvent(component string) (action string, ts int64, ok bool) {
	m := eventNameRE.FindStringSubmatch(component)
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return "", 0, false
	}
	return m[1], n, true
}

// MirrorRef maps a ref on a remote to the local transient mirror namespace
// used when everref needs the ref's objects without touching user-visible
// refs.
func MirrorRef(remote, remoteRef string) string {
	return "refs/everref/mirror/" + remote + "/" + strings.TrimPrefix(remoteRef, "refs/")
}

// Resolver turns the short names users type into canonical paths, the way
// git resolves a refname: refs/heads/ first, then refs/remotes/. A name that
// matches both is an error asking for the canonical form (design §7).
type Resolver struct {
	// LocalBranchExists reports whether refs/heads/<name> exists.
	LocalBranchExists func(name string) (bool, error)
	// RemoteNames lists the repository's configured remotes.
	RemoteNames []string
}

// Resolve accepts canonical paths, full ref names, and short names.
func (rs Resolver) Resolve(arg string) (RefPath, error) {
	s := strings.TrimPrefix(arg, "refs/")
	first, _, _ := strings.Cut(s, "/")
	if first == "heads" || first == "tags" || first == "remotes" {
		return Parse(s)
	}

	var candidates []RefPath
	if rs.LocalBranchExists != nil {
		ok, err := rs.LocalBranchExists(arg)
		if err != nil {
			return RefPath{}, err
		}
		if ok {
			candidates = append(candidates, RefPath{Kind: Branch, Name: arg})
		}
	}
	if remote, rest, ok := strings.Cut(arg, "/"); ok && rest != "" {
		for _, r := range rs.RemoteNames {
			if r == remote {
				rp := RefPath{Remote: remote, Kind: Branch, Name: rest}
				if tag, hasTag := strings.CutPrefix(rest, "tags/"); hasTag && tag != "" {
					rp = RefPath{Remote: remote, Kind: Tag, Name: tag}
				}
				candidates = append(candidates, rp)
				break
			}
		}
	}
	switch len(candidates) {
	case 0:
		return RefPath{}, fmt.Errorf("%q matches no local branch and no <remote>/<branch> of a configured remote; use a canonical path such as heads/%s", arg, arg)
	case 1:
		return candidates[0], nil
	default:
		var forms []string
		for _, c := range candidates {
			forms = append(forms, c.Canonical())
		}
		sort.Strings(forms)
		return RefPath{}, fmt.Errorf("%q is ambiguous (%s); use the canonical form", arg, strings.Join(forms, " or "))
	}
}

// Package journal implements the per-ref timeline of design §5.3: a chain of
// empty-tree commits on the backup remote whose messages record every
// observed movement of a ref's tip. Event refs keep commits alive; the
// journal says when each tip was seen, which is what makes `restore --at`
// exact.
package journal

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/daojyun/git-everref/internal/gitx"
	"github.com/daojyun/git-everref/internal/refpath"
)

// Entry is one observation. Its stable wire format is the commit message:
//
//	<action> <canonical-ref> <tip-oid>
//
//	Everref-Ref: <canonical-ref>
//	Everref-Action: created | fast-forward | regressed | deleted
//	Everref-Lineage: created_<ts>
//	Everref-Tip: <oid>
type Entry struct {
	Action  string
	Ref     string // canonical path
	Lineage string // event name of the lineage this observation belongs to
	Tip     string
}

// Message renders the commit message for an entry.
func (e Entry) Message() string {
	return fmt.Sprintf("%s %s %s\n\nEverref-Ref: %s\nEverref-Action: %s\nEverref-Lineage: %s\nEverref-Tip: %s\n",
		e.Action, e.Ref, e.Tip, e.Ref, e.Action, e.Lineage, e.Tip)
}

// ParseMessage reads an entry back from a commit message; ok is false for
// commits that are not everref journal entries.
func ParseMessage(msg string) (Entry, bool) {
	var e Entry
	found := false
	for _, line := range strings.Split(msg, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ": ")
		if !ok {
			continue
		}
		switch k {
		case "Everref-Ref":
			e.Ref = v
			found = true
		case "Everref-Action":
			e.Action = v
		case "Everref-Lineage":
			e.Lineage = v
		case "Everref-Tip":
			e.Tip = v
		}
	}
	return e, found && e.Tip != "" && e.Action != ""
}

// TimedEntry pairs an Entry with its observation time.
type TimedEntry struct {
	Entry
	When int64
}

// ParseDump reads gitx.CommitLog output (records separated by 0x1e, the
// committer time split from the body by 0x00) into entries, newest first.
// Foreign commits in the chain are skipped.
func ParseDump(out string) []TimedEntry {
	var entries []TimedEntry
	for _, rec := range strings.Split(out, "\x1e") {
		ts, body, found := strings.Cut(strings.TrimSpace(rec), "\x00")
		if !found {
			continue
		}
		when, err := strconv.ParseInt(strings.TrimSpace(ts), 10, 64)
		if err != nil {
			continue
		}
		if e, ok := ParseMessage(body); ok {
			entries = append(entries, TimedEntry{Entry: e, When: when})
		}
	}
	return entries
}

// EntryAt returns the newest journal entry observed at or before cutoff.
// ok is false when the journal is missing or has no entry that old — the
// ref did not exist then.
func EntryAt(g *gitx.Git, remote, jref, head string, cutoff int64) (TimedEntry, bool, error) {
	if head == "" {
		return TimedEntry{}, false, nil
	}
	if err := ensureLocal(g, remote, jref, head); err != nil {
		return TimedEntry{}, false, err
	}
	out, err := g.CommitLog(head)
	if err != nil {
		return TimedEntry{}, false, err
	}
	for _, e := range ParseDump(out) {
		if e.When <= cutoff {
			return e, true, nil
		}
	}
	return TimedEntry{}, false, nil
}

// ensureLocal makes sure the journal head commit is present locally,
// fetching it into the transient mirror namespace when needed.
func ensureLocal(g *gitx.Git, remote, jref, head string) error {
	if head == "" || g.HasObject(head) {
		return nil
	}
	return g.Fetch(remote, "+"+jref+":"+refpath.MirrorRef(remote, jref))
}

// Last returns the newest entry of a journal whose head is already known
// from a snapshot; ok is false when the journal is empty or foreign.
func Last(g *gitx.Git, remote, jref, head string) (Entry, bool, error) {
	if head == "" {
		return Entry{}, false, nil
	}
	if err := ensureLocal(g, remote, jref, head); err != nil {
		return Entry{}, false, err
	}
	msg, err := g.CommitMessage(head)
	if err != nil {
		return Entry{}, false, err
	}
	e, ok := ParseMessage(msg)
	return e, ok, nil
}

// Append adds one entry on top of the journal's current head and pushes it.
// Appending is a fast-forward by construction; when another clone appended
// first, the push is rejected, the new head is fetched, and the entry is
// re-appended on top (design §5.3).
func Append(g *gitx.Git, remote, jref, head string, e Entry, when time.Time) (newHead string, err error) {
	const attempts = 3
	for i := 0; i < attempts; i++ {
		if err := ensureLocal(g, remote, jref, head); err != nil {
			return "", err
		}
		tree, err := g.EmptyTree()
		if err != nil {
			return "", err
		}
		var parents []string
		if head != "" {
			parents = []string{head}
		}
		oid, err := g.CommitTree(tree, parents, e.Message(), when)
		if err != nil {
			return "", err
		}
		err = g.Push(remote, oid, jref)
		if err == nil {
			return oid, nil
		}
		var rej *gitx.PushRejectedError
		if !errors.As(err, &rej) || !rej.Retryable() {
			return "", err
		}
		refs, lserr := g.LsRemote(remote, jref)
		if lserr != nil {
			return "", lserr
		}
		head = refs[jref]
	}
	return "", fmt.Errorf("journal %s on %s: still contended after %d attempts", jref, remote, attempts)
}

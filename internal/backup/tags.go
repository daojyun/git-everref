package backup

import (
	"fmt"
	"sort"
	"strings"

	"github.com/daojyun/git-everref/internal/eventlog"
	"github.com/daojyun/git-everref/internal/journal"
	"github.com/daojyun/git-everref/internal/refpath"
)

// BackupTags backs one tag source up to one backup remote: every tag of the
// repository itself (source "local"), or every tag the source remote
// advertises, fetched into the transient mirror namespace and never into
// the repository's own refs/tags/ (design §2.1). Tag event refs live under
// refs/tags/ on the backup, where git refuses any in-place update, so a
// moved tag always starts a new lineage — tags have no fast-forward and no
// regression, which keeps their decision table three rows long.
func (e *Engine) BackupTags(remote, source string) []Result {
	current, sourceRP, err := e.tagTips(source)
	if err != nil {
		// An unreachable source must never look like deletions (§2.1).
		return []Result{{Ref: sourceRP, Remote: remote, Outcome: OutcomeSkipped, Err: err}}
	}
	snap, err := e.snapshot(remote)
	if err != nil {
		return []Result{{Ref: sourceRP, Remote: remote, Outcome: OutcomeSkipped, Err: err}}
	}

	// The working set is every tag that exists now or ever left a log.
	prefix := sourceRP.Canonical() // "tags/…" or "remotes/<src>/tags/…" minus the name
	names := map[string]bool{}
	for name := range current {
		names[name] = true
	}
	for canonical, log := range snap.Logs {
		if rest, ok := strings.CutPrefix(canonical, prefix); ok && len(log.Events) > 0 {
			names[rest] = true
		}
	}
	var sorted []string
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)

	var results []Result
	for _, name := range sorted {
		rp := refpath.RefPath{Kind: refpath.Tag, Name: name}
		if source != "local" {
			rp.Remote = source
		}
		if err := refpath.CheckName(rp.Canonical()); err != nil {
			results = append(results, Result{Ref: rp, Remote: remote, Outcome: OutcomeSkipped, Warning: true,
				Err: fmt.Errorf("tag not backed up: %v", err)})
			continue
		}
		tip, exists := current[name]
		results = append(results, e.oneTagAttemptLoop(rp, remote, tip, exists))
	}
	return results
}

// tagTips enumerates a source's tags as name → oid (the tag object for an
// annotated tag, so the annotation itself is preserved on the backup). The
// returned RefPath is the source's namespace prefix, used for reporting.
func (e *Engine) tagTips(source string) (map[string]string, refpath.RefPath, error) {
	if source == "local" {
		rp := refpath.RefPath{Kind: refpath.Tag}
		refs, err := e.G.ForEachRef("refs/tags")
		if err != nil {
			return nil, rp, err
		}
		tips := map[string]string{}
		for ref, oid := range refs {
			if name, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
				tips[name] = oid
			}
		}
		return tips, rp, nil
	}
	rp := refpath.RefPath{Remote: source, Kind: refpath.Tag}
	adv, err := e.G.LsRemote(source, "refs/tags/*")
	if err != nil {
		return nil, rp, fmt.Errorf("source remote %q unreachable: %w", source, err)
	}
	tips := map[string]string{}
	for ref, oid := range adv {
		if name, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
			tips[name] = oid
		}
	}
	if len(tips) > 0 && !e.Plan {
		// Fetch first, always — into the mirror namespace only (§2.1).
		if err := e.G.Fetch(source, "+refs/tags/*:refs/everref/mirror/"+source+"/tags/*"); err != nil {
			return nil, rp, fmt.Errorf("fetching %q's tags: %w", source, err)
		}
	}
	return tips, rp, nil
}

func (e *Engine) oneTagAttemptLoop(rp refpath.RefPath, remote, tip string, exists bool) Result {
	const attempts = 3
	var res Result
	for i := 0; i < attempts; i++ {
		var retry bool
		res, retry = e.tagAttempt(rp, remote, tip, exists)
		if !retry {
			return res
		}
		e.refresh(remote)
	}
	res.Outcome = OutcomeSkipped
	if res.Err == nil {
		res.Err = fmt.Errorf("still contended after %d attempts", attempts)
	}
	return res
}

// tagAttempt is the per-tag decision: equal → nothing; present without an
// active lineage → new lineage; present but different → new lineage (the
// old one freezes, exactly like a branch rewrite); absent → tombstone.
func (e *Engine) tagAttempt(rp refpath.RefPath, remote, tip string, exists bool) (res Result, retry bool) {
	res = Result{Ref: rp, Remote: remote, Planned: e.Plan}
	canonical := rp.Canonical()
	snap, err := e.snapshot(remote)
	if err != nil {
		res.Outcome, res.Err = OutcomeSkipped, err
		return res, false
	}
	log := snap.Get(canonical)
	active := log.Active()
	now := e.now()

	appendJournal := func(action, lineage, tipOID string) error {
		if e.Plan {
			return nil
		}
		head, err := journal.Append(e.G, remote, rp.JournalRef(), log.Journal, journal.Entry{
			Action: action, Ref: canonical, Lineage: lineage, Tip: tipOID,
		}, now)
		if err == nil {
			log.Journal = head
		}
		return err
	}

	switch {
	case !exists && active == nil:
		if n := len(log.Events); n > 0 {
			last := log.Events[n-1]
			res.Outcome, res.Event, res.OldOID = OutcomeGone, last.Name, last.OID
		} else {
			res.Outcome = OutcomeNeverSeen
		}
		return res, false

	case !exists:
		name := log.NextEventName(eventlog.Deleted, now.Unix())
		res.Outcome, res.Event, res.Frozen, res.OldOID = OutcomeDeleted, name, active.Name, active.OID
		if e.Plan {
			return res, false
		}
		if err := e.ensureObject(remote, rp.EventRef(active.Name), active.OID); err != nil {
			res.Outcome, res.Err = OutcomeSkipped, err
			return res, false
		}
		if err := e.G.Push(remote, active.OID, rp.EventRef(name)); err != nil {
			return e.pushFailure(res, err)
		}
		log.Record(name, active.OID)
		res.Err = appendJournal("deleted", active.Name, active.OID)
		return res, false

	case active != nil && tip == active.OID:
		res.Outcome, res.Event, res.NewOID = OutcomeUpToDate, active.Name, tip
		return res, false

	default:
		name := log.NextEventName(eventlog.Created, now.Unix())
		res.Event, res.NewOID = name, tip
		if active != nil {
			res.Outcome, res.Frozen, res.OldOID = OutcomeRetagged, active.Name, active.OID
		} else {
			res.Outcome = OutcomeNew
		}
		if e.Plan {
			return res, false
		}
		if err := e.G.Push(remote, tip, rp.EventRef(name)); err != nil {
			return e.pushFailure(res, err)
		}
		log.Record(name, tip)
		res.Err = appendJournal("created", name, tip)
		return res, false
	}
}

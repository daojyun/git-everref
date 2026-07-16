// Package backup is the run engine: it refreshes bridged sources, reads each
// backup remote's live state, applies the decision table, and executes the
// verdict with only additive pushes. Correctness comes from the remotes —
// every run re-reads them, and git's rejection of non-fast-forward pushes is
// the final safeguard (design §3).
package backup

import (
	"errors"
	"fmt"
	"time"

	"github.com/daojyun/git-everref/internal/eventlog"
	"github.com/daojyun/git-everref/internal/gitcfg"
	"github.com/daojyun/git-everref/internal/gitx"
	"github.com/daojyun/git-everref/internal/journal"
	"github.com/daojyun/git-everref/internal/refpath"
)

// Outcome describes what happened (or, in plan mode, would happen) for one
// ref against one backup remote.
type Outcome int

const (
	OutcomeUpToDate      Outcome = iota
	OutcomeNew                   // first lineage created
	OutcomeFastForwarded         // active lineage advanced
	OutcomeDiverged              // history rewritten; new lineage, old frozen
	OutcomeRegressed             // tip moved back to an ancestor; journal only
	OutcomeRetagged              // a tag moved: new lineage, old one frozen
	OutcomeDeleted               // tombstone written
	OutcomeGone                  // absent, and its deletion is already recorded
	OutcomeNeverSeen             // protected but absent, nothing recorded yet
	OutcomeSkipped               // nothing written; Err says why
)

// Result is the report for one (ref, backup remote) pair.
type Result struct {
	Ref     refpath.RefPath
	Remote  string
	Outcome Outcome
	Event   string // event name involved (created_… / deleted_…)
	Frozen  string // the previously active lineage (divergence, tombstones)
	OldOID  string
	NewOID  string
	Fetched bool // a bridged tip was actually refreshed from its source
	Planned bool // true when produced without writing (plan mode / dry run)
	// Warning marks a skip that is advice, not failure — e.g. a tag whose
	// name uses a reserved component: it cannot be backed up, but it must
	// not fail every run until someone renames it.
	Warning bool
	Err     error
}

// Engine executes backups for one repository.
type Engine struct {
	G   *gitx.Git
	Now func() time.Time
	// Plan computes decisions but writes nothing to any backup remote
	// (status and --dry-run). Object fetches still happen where possible
	// so ancestry can be tested; they are invisible to the user.
	Plan bool

	snapshots map[string]*eventlog.Snapshot
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// snapshot reads (once per run per remote) everything the backup remote
// holds under the everref namespaces.
func (e *Engine) snapshot(remote string) (*eventlog.Snapshot, error) {
	if e.snapshots == nil {
		e.snapshots = make(map[string]*eventlog.Snapshot)
	}
	if s, ok := e.snapshots[remote]; ok {
		return s, nil
	}
	refs, err := e.G.LsRemote(remote, "refs/heads/everref/*", "refs/tags/everref/*")
	if err != nil {
		return nil, err
	}
	s := eventlog.ParseSnapshot(refs)
	e.snapshots[remote] = s
	return s, nil
}

// refresh drops a cached snapshot so a rejected push can be re-decided from
// the remote's new state.
func (e *Engine) refresh(remote string) {
	delete(e.snapshots, remote)
}

// Backup runs the full decision-and-write cycle for one protected ref
// against all its backup remotes.
func (e *Engine) Backup(p *gitcfg.Protected) []Result {
	sourceTip, sourceExists, fetched, err := e.sourceTip(p.Path)
	results := make([]Result, 0, len(p.Remotes))
	if err != nil {
		// An unreachable source must never look like a deletion
		// (design §2.1): skip with an error, write nothing.
		for _, remote := range p.Remotes {
			results = append(results, Result{Ref: p.Path, Remote: remote, Outcome: OutcomeSkipped, Err: err})
		}
		return results
	}
	for _, remote := range p.Remotes {
		r := e.one(p.Path, remote, sourceTip, sourceExists)
		r.Fetched = fetched
		results = append(results, r)
	}
	return results
}

// sourceTip determines S. For a bridged ref the source remote is contacted
// first: its advertisement decides existence, and a fetch refreshes the
// local view before any decision (fetch first, always — design §2.1). S is
// read back from the tracking ref after the fetch, so the tip decided on is
// always one whose objects are present locally.
func (e *Engine) sourceTip(rp refpath.RefPath) (oid string, exists, fetched bool, err error) {
	if rp.Remote == "" {
		oid, ok, err := e.G.RevParse(rp.SourceRef())
		return oid, ok, false, err
	}
	adv := rp.RemoteAdvertisedRef()
	refs, err := e.G.LsRemote(rp.Remote, adv)
	if err != nil {
		return "", false, false, fmt.Errorf("source remote %q unreachable: %w", rp.Remote, err)
	}
	tip, ok := refs[adv]
	if !ok {
		return "", false, false, nil
	}
	if !e.Plan || !e.G.HasObject(tip) {
		if err := e.G.Fetch(rp.Remote, "+"+adv+":"+rp.SourceRef()); err != nil {
			return "", false, false, fmt.Errorf("fetching %s from %q: %w", adv, rp.Remote, err)
		}
		fetched = true
		if local, found, err := e.G.RevParse(rp.SourceRef()); err == nil && found {
			tip = local
		}
	}
	return tip, true, fetched, nil
}

// one decides and executes for a single (ref, remote) pair, re-deciding
// from fresh remote state when a concurrent writer wins a push race.
func (e *Engine) one(rp refpath.RefPath, remote, sourceTip string, sourceExists bool) Result {
	const attempts = 3
	var res Result
	for i := 0; i < attempts; i++ {
		var retry bool
		res, retry = e.attempt(rp, remote, sourceTip, sourceExists)
		if !retry {
			return res
		}
		e.refresh(remote)
	}
	// Contended past every attempt: nothing was written for this ref, and
	// the report must say so rather than describe the write that failed.
	res.Outcome = OutcomeSkipped
	if res.Err == nil {
		res.Err = fmt.Errorf("still contended after %d attempts", attempts)
	}
	return res
}

func (e *Engine) attempt(rp refpath.RefPath, remote, sourceTip string, sourceExists bool) (res Result, rejected bool) {
	res = Result{Ref: rp, Remote: remote, Planned: e.Plan}
	canonical := rp.Canonical()

	snap, err := e.snapshot(remote)
	if err != nil {
		res.Outcome, res.Err = OutcomeSkipped, err
		return res, false
	}
	log := snap.Get(canonical)
	active := log.Active()

	facts := eventlog.Facts{SourceExists: sourceExists, HasActive: active != nil}
	if facts.SourceExists && facts.HasActive {
		facts.SEqualsB = sourceTip == active.OID
		if !facts.SEqualsB {
			if err := e.ensureObject(remote, rp.EventRef(active.Name), active.OID); err != nil {
				res.Outcome, res.Err = OutcomeSkipped, err
				return res, false
			}
			if facts.SInB, err = e.properAncestor(sourceTip, active.OID); err != nil {
				res.Outcome, res.Err = OutcomeSkipped, err
				return res, false
			}
			if facts.BInS, err = e.properAncestor(active.OID, sourceTip); err != nil {
				res.Outcome, res.Err = OutcomeSkipped, err
				return res, false
			}
		}
	}

	op := eventlog.Decide(facts)
	now := e.now()
	jref := rp.JournalRef()

	appendJournal := func(action, lineage, tip string) error {
		if e.Plan {
			return nil
		}
		head, err := journal.Append(e.G, remote, jref, log.Journal, journal.Entry{
			Action: action, Ref: canonical, Lineage: lineage, Tip: tip,
		}, now)
		if err == nil {
			log.Journal = head
		}
		return err
	}

	switch op {
	case eventlog.OpNone:
		if !facts.HasActive {
			if n := len(log.Events); n > 0 {
				last := log.Events[n-1]
				res.Outcome, res.Event, res.OldOID = OutcomeGone, last.Name, last.OID
			} else {
				res.Outcome = OutcomeNeverSeen
			}
			return res, false
		}
		res.Outcome, res.Event, res.NewOID = OutcomeUpToDate, active.Name, active.OID
		// Self-heal a journal that missed an entry (e.g. a run
		// interrupted between event push and journal append).
		if !e.Plan {
			if err := e.repairJournal(remote, rp, log, active, now); err != nil {
				res.Err = err
			}
		}
		return res, false

	case eventlog.OpCreate:
		name := log.NextEventName(eventlog.Created, now.Unix())
		res.Event, res.NewOID = name, sourceTip
		if facts.HasActive {
			res.Outcome, res.Frozen, res.OldOID = OutcomeDiverged, active.Name, active.OID
		} else {
			res.Outcome = OutcomeNew
		}
		if e.Plan {
			return res, false
		}
		if err := e.G.Push(remote, sourceTip, rp.EventRef(name)); err != nil {
			return e.pushFailure(res, err)
		}
		log.Record(name, sourceTip)
		res.Err = appendJournal("created", name, sourceTip)
		return res, false

	case eventlog.OpFastForward:
		res.Outcome, res.Event = OutcomeFastForwarded, active.Name
		res.OldOID, res.NewOID = active.OID, sourceTip
		if e.Plan {
			return res, false
		}
		if err := e.G.Push(remote, sourceTip, rp.EventRef(active.Name)); err != nil {
			return e.pushFailure(res, err)
		}
		log.Record(active.Name, sourceTip)
		res.Err = appendJournal("fast-forward", active.Name, sourceTip)
		return res, false

	case eventlog.OpRegress:
		res.Outcome, res.Event = OutcomeRegressed, active.Name
		res.OldOID, res.NewOID = active.OID, sourceTip
		if e.Plan {
			return res, false
		}
		last, ok, err := journal.Last(e.G, remote, jref, log.Journal)
		if err != nil {
			res.Err = err
			return res, false
		}
		if ok && last.Tip == sourceTip {
			return res, false // already recorded; stay idempotent
		}
		res.Err = appendJournal("regressed", active.Name, sourceTip)
		return res, false

	case eventlog.OpTombstone:
		name := log.NextEventName(eventlog.Deleted, now.Unix())
		res.Outcome, res.Event, res.Frozen = OutcomeDeleted, name, active.Name
		if e.Plan {
			res.OldOID = active.OID
			return res, false
		}
		// A tombstone push is a plain ref creation, so git offers no
		// rejection safety net against a concurrent fast-forward of the
		// lineage; re-read its tip just before pinning it.
		if fresh, lerr := e.G.LsRemote(remote, rp.EventRef(active.Name)); lerr == nil {
			if cur, ok := fresh[rp.EventRef(active.Name)]; ok && cur != "" {
				active.OID = cur
			}
		}
		res.OldOID = active.OID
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
	}
	res.Err = fmt.Errorf("internal: unhandled decision %v", op)
	return res, false
}

// pushFailure classifies a failed push: a lost race is worth re-deciding
// from fresh remote state; anything else — including a permanent policy
// refusal by the remote — is reported as skipped, exactly once.
func (e *Engine) pushFailure(res Result, err error) (Result, bool) {
	res.Err = err
	var rej *gitx.PushRejectedError
	if errors.As(err, &rej) && rej.Retryable() {
		return res, true
	}
	res.Outcome = OutcomeSkipped
	return res, false
}

// repairJournal appends the entry a crashed earlier run failed to write, so
// the timeline converges to the event refs. Cheap in the steady state: the
// journal head we authored is already a local object.
func (e *Engine) repairJournal(remote string, rp refpath.RefPath, log *eventlog.Log, active *eventlog.Event, now time.Time) error {
	last, ok, err := journal.Last(e.G, remote, rp.JournalRef(), log.Journal)
	if err != nil {
		return err
	}
	if ok && last.Tip == active.OID {
		return nil
	}
	action := "fast-forward"
	if !ok {
		action = "created"
	}
	head, err := journal.Append(e.G, remote, rp.JournalRef(), log.Journal, journal.Entry{
		Action: action, Ref: rp.Canonical(), Lineage: active.Name, Tip: active.OID,
	}, now)
	if err == nil {
		log.Journal = head
	}
	return err
}

// ensureObject makes a remote-side object usable locally for ancestry tests
// and tombstone pushes, fetching it into the transient mirror namespace only
// when missing.
func (e *Engine) ensureObject(remote, remoteRef, oid string) error {
	if e.G.HasObject(oid) {
		return nil
	}
	return e.G.Fetch(remote, "+"+remoteRef+":"+refpath.MirrorRef(remote, remoteRef))
}

// properAncestor reports a ⊂ b strictly.
func (e *Engine) properAncestor(a, b string) (bool, error) {
	if a == b {
		return false, nil
	}
	return e.G.IsAncestor(a, b)
}

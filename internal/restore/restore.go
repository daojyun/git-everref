// Package restore rebuilds refs from the event logs on backup remotes: the
// currently-active set, or — replaying the journal — the set as of any past
// moment (design §6). It writes only local refs, never touches any remote,
// and never overwrites an existing ref. With several backup remotes it
// reconciles their logs first and refuses to write anything when they
// genuinely conflict (design §6.1).
package restore

import (
	"fmt"
	"sort"
	"time"

	"github.com/daojyun/git-everref/internal/eventlog"
	"github.com/daojyun/git-everref/internal/gitx"
	"github.com/daojyun/git-everref/internal/journal"
	"github.com/daojyun/git-everref/internal/refpath"
)

// Options select what to restore.
type Options struct {
	At             time.Time // the moment to reconstruct
	HasAt          bool
	Branches       bool // restrict scope to branches
	Tags           bool // restrict scope to tags
	IncludeDeleted bool // also materialise refs whose latest event is a deletion
	DryRun         bool
}

// Status classifies one ref's outcome.
type Status int

const (
	StatusRestored Status = iota
	StatusInPlace         // target already points at the wanted tip
	StatusSkipped         // nothing written; Note says why
	StatusFailed          // an operation failed; Note says how
)

// Item reports one ref's outcome.
type Item struct {
	Canonical string
	Target    string // local ref written (or that would be)
	Tip       string
	From      string // remote whose log supplied the view
	Lineage   string
	Status    Status
	Note      string
	Planned   bool // dry run: nothing was written
}

// ConflictView is one remote's side of a disagreement.
type ConflictView struct {
	Remote string
	Event  string
	OID    string
}

// Conflict is a per-ref disagreement between backup remotes that subsetting
// cannot explain; restore writes nothing when any exists.
type Conflict struct {
	Canonical string
	Views     []ConflictView
}

// RemoteLog is one backup remote's view of one ref.
type RemoteLog struct {
	Remote string
	Log    *eventlog.Log
}

// Ancestry reports whether commit a is an ancestor of commit b.
type Ancestry func(a, b string) (bool, error)

// subsetOf reports whether view a is contained in view b: everything a
// preserves, b preserves too, and a's current lifecycle state is one b has
// either matched or moved past. Event names take no part — each remote
// names its lineages independently, so equal names across remotes are
// coincidence (design §6.1). Three checks:
//
//   - every tip a pins is equal to, or an ancestor of, some tip b pins —
//     b keeps all of a's commits reachable;
//   - a terminal deletion in a is known to b: b records a tombstone at the
//     same tip or a descendant of it — the two remotes saw the same death,
//     possibly after watching different amounts of history;
//   - a terminal activity in a is never absorbed by a terminal deletion in
//     b that was not observed strictly later: when the tombstone's time is
//     at or before a's last activity, a may have seen the ref alive after
//     b saw it die, so neither view contains the other. Equality counts as
//     ambiguous deliberately — same-second bursts bump event names ahead
//     of the wall clock (§5), so equal timestamps are exactly where bump
//     distortion and clock skew land; the resulting conflict is transient
//     and heals on the next run.
//
// For tag refs, exactTips must be set: a tag lineage's tip never moves, so
// a stale view's tips always match a fuller view's exactly — and ancestry
// would peel tag objects to their commits, silently merging two *different*
// tag objects that annotate the same commit. Exact object identity is the
// only containment a tag deserves.
//
// The last rule compares observation times across remotes; §13's sane-clock
// assumption applies. Cost is O(|a|·|b|) ancestry checks per direction —
// fine for the two or three backup remotes a repository realistically has.
func subsetOf(a, b *eventlog.Log, anc Ancestry, exactTips bool) (bool, error) {
	containedIn := func(oid string) (bool, error) {
		for j := range b.Events {
			if b.Events[j].OID == oid {
				return true, nil
			}
			if exactTips {
				continue
			}
			ok, err := anc(oid, b.Events[j].OID)
			if err != nil || ok {
				return ok, err
			}
		}
		return false, nil
	}
	for i := range a.Events {
		ok, err := containedIn(a.Events[i].OID)
		if err != nil || !ok {
			return ok, err
		}
	}
	if len(a.Events) == 0 {
		return true, nil
	}
	last := a.Events[len(a.Events)-1]
	if last.Action == eventlog.Deleted {
		known := false
		for j := range b.Events {
			bev := b.Events[j]
			if bev.Action != eventlog.Deleted {
				continue
			}
			if bev.OID == last.OID {
				known = true
				break
			}
			ok, err := anc(last.OID, bev.OID)
			if err != nil {
				return false, err
			}
			if ok {
				known = true
				break
			}
		}
		if !known {
			return false, nil
		}
	} else if n := len(b.Events); n > 0 {
		if bLast := b.Events[n-1]; bLast.Action == eventlog.Deleted && bLast.TS <= last.TS {
			return false, nil
		}
	}
	return true, nil
}

// Reconcile returns every remote whose log contains all the others'
// (design §6.1). An empty result means the remotes genuinely conflict.
// exactTips must be set for tag refs (see subsetOf).
func Reconcile(logs []RemoteLog, anc Ancestry, exactTips bool) ([]RemoteLog, error) {
	var dominators []RemoteLog
	for i := range logs {
		dominates := true
		for j := range logs {
			if i == j {
				continue
			}
			ok, err := subsetOf(logs[j].Log, logs[i].Log, anc, exactTips)
			if err != nil {
				return nil, err
			}
			if !ok {
				dominates = false
				break
			}
		}
		if dominates {
			dominators = append(dominators, logs[i])
		}
	}
	return dominators, nil
}

// pickWinner orders equally-complete views deterministically: most events
// first (a richer log records lifecycle facts containment alone cannot see,
// e.g. a recreation at an unchanged tip), then journal presence, then
// journal depth (a deeper timeline serves --at further back), then name.
func pickWinner(dominators []RemoteLog, depth func(RemoteLog) int) RemoteLog {
	best := dominators[0]
	for _, cand := range dominators[1:] {
		if betterView(cand, best, depth) {
			best = cand
		}
	}
	return best
}

func betterView(x, y RemoteLog, depth func(RemoteLog) int) bool {
	if len(x.Log.Events) != len(y.Log.Events) {
		return len(x.Log.Events) > len(y.Log.Events)
	}
	xj, yj := x.Log.Journal != "", y.Log.Journal != ""
	if xj != yj {
		return xj
	}
	if xj && yj && x.Log.Journal != y.Log.Journal {
		if dx, dy := depth(x), depth(y); dx != dy {
			return dx > dy
		}
	}
	return x.Remote < y.Remote
}

type source struct{ remote, ref string }

// Restorer executes one restore invocation.
type Restorer struct {
	G       *gitx.Git
	Remotes []string
	Opt     Options

	snaps     map[string]*eventlog.Snapshot
	objSource map[string]source
	headRef   string
}

// Run reconciles, plans, and (unless dry-run) writes local refs. Conflicts
// are returned instead of partially applied: when any exist, nothing was
// written at all.
func (r *Restorer) Run() ([]Item, []Conflict, error) {
	r.snaps = make(map[string]*eventlog.Snapshot)
	r.objSource = make(map[string]source)
	for _, remote := range r.Remotes {
		refs, err := r.G.LsRemote(remote, "refs/heads/everref/*", "refs/tags/everref/*")
		if err != nil {
			return nil, nil, fmt.Errorf("reading backup remote %q: %w\nrestore reconciles every linked remote; use --remote <name> to restore from one", remote, err)
		}
		r.snaps[remote] = eventlog.ParseSnapshot(refs)
		for ref, oid := range refs {
			if _, ok := r.objSource[oid]; !ok {
				r.objSource[oid] = source{remote, ref}
			}
		}
	}
	// Only the checked-out-branch hint depends on HEAD; an error reading
	// it must not fail the restore.
	if name, ok, err := r.G.CurrentBranch(); err == nil && ok {
		r.headRef = "refs/heads/" + name
	}

	seen := map[string]bool{}
	var canonicals []string
	for _, snap := range r.snaps {
		for c, l := range snap.Logs {
			if len(l.Events) > 0 && !seen[c] {
				seen[c] = true
				canonicals = append(canonicals, c)
			}
		}
	}
	sort.Strings(canonicals)

	var plans []Item
	var conflicts []Conflict
	for _, c := range canonicals {
		rp, err := refpath.Parse(c)
		if err != nil {
			continue // a foreign entry under everref/; not ours to restore
		}
		if r.Opt.Branches && rp.Kind != refpath.Branch {
			continue
		}
		if r.Opt.Tags && rp.Kind != refpath.Tag {
			continue
		}
		item, conflict := r.plan(c, rp)
		if conflict != nil {
			conflicts = append(conflicts, *conflict)
			continue
		}
		plans = append(plans, item)
	}

	// A single conflict aborts the whole restore before any write: silently
	// restoring an arbitrary view could resurrect an outdated state while a
	// fresher one exists elsewhere (design §6.1).
	if len(conflicts) > 0 {
		return nil, conflicts, nil
	}

	var items []Item
	for _, it := range plans {
		items = append(items, r.apply(it))
	}
	return items, nil, nil
}

// plan reconciles one ref and decides its target tip; it writes nothing.
func (r *Restorer) plan(c string, rp refpath.RefPath) (Item, *Conflict) {
	item := Item{Canonical: c, Target: targetRef(rp), Planned: r.Opt.DryRun}

	var logs []RemoteLog
	for _, remote := range r.Remotes {
		logs = append(logs, RemoteLog{remote, r.snaps[remote].Get(c)})
	}
	dominators, err := Reconcile(logs, r.ancestry, rp.Kind == refpath.Tag)
	if err != nil {
		item.Status, item.Note = StatusFailed, err.Error()
		return item, nil
	}
	if len(dominators) == 0 {
		conflict := &Conflict{Canonical: c}
		for _, rl := range logs {
			if n := len(rl.Log.Events); n > 0 {
				last := rl.Log.Events[n-1]
				conflict.Views = append(conflict.Views, ConflictView{rl.Remote, last.Name, last.OID})
			}
		}
		return Item{}, conflict
	}
	win := pickWinner(dominators, func(rl RemoteLog) int {
		if err := r.fetchInto(rl.Remote, rp.JournalRef(), rl.Log.Journal); err != nil {
			return 0
		}
		n, err := r.G.RevListCount(rl.Log.Journal)
		if err != nil {
			return 0
		}
		return n
	})
	item.From = win.Remote
	log := win.Log

	if !r.Opt.HasAt {
		if active := log.Active(); active != nil {
			item.Tip, item.Lineage = active.OID, active.Name
			return item, nil
		}
		last := log.Events[len(log.Events)-1]
		if !r.Opt.IncludeDeleted {
			item.Status = StatusSkipped
			item.Note = "deleted (" + last.Name + "); --include-deleted materialises its last tip"
			return item, nil
		}
		item.Tip, item.Lineage = last.OID, last.Name
		item.Note = "deleted ref materialised at its last recorded tip"
		return item, nil
	}

	cutoff := r.Opt.At.Unix()
	if log.Journal != "" {
		entry, found, err := journal.EntryAt(r.G, win.Remote, rp.JournalRef(), log.Journal, cutoff)
		if err != nil {
			item.Status, item.Note = StatusFailed, err.Error()
			return item, nil
		}
		if !found {
			item.Status, item.Note = StatusSkipped, "did not exist at the given time"
			return item, nil
		}
		if entry.Action == "deleted" && !r.Opt.IncludeDeleted {
			item.Status = StatusSkipped
			item.Note = "deleted at the given time; --include-deleted materialises its last tip"
			return item, nil
		}
		item.Tip, item.Lineage = entry.Tip, entry.Lineage
		return item, nil
	}

	// A backup without a journal (written by some foreign tool): fall back
	// to committer dates and say so — a rewrite can forge those (design §6).
	ev := eventAt(log, cutoff)
	if ev == nil {
		item.Status, item.Note = StatusSkipped, "did not exist at the given time"
		return item, nil
	}
	item.Note = "no journal on " + win.Remote + "; tip chosen by committer date, which a rewrite can forge"
	if ev.Action == eventlog.Deleted {
		if !r.Opt.IncludeDeleted {
			item.Status = StatusSkipped
			item.Note = "deleted at the given time; --include-deleted materialises its last tip"
			return item, nil
		}
		item.Tip, item.Lineage = ev.OID, ev.Name
		return item, nil
	}
	if err := r.ensureObject(ev.OID); err != nil {
		item.Status, item.Note = StatusFailed, err.Error()
		return item, nil
	}
	tip, ok, err := r.G.RevListBefore(ev.OID, cutoff)
	if err != nil {
		item.Status, item.Note = StatusFailed, err.Error()
		return item, nil
	}
	if !ok {
		item.Status, item.Note = StatusSkipped, "no commit on the lineage is old enough"
		return item, nil
	}
	item.Tip, item.Lineage = tip, ev.Name
	return item, nil
}

// apply writes one planned ref, honouring never-overwrite and dry-run.
func (r *Restorer) apply(item Item) Item {
	if item.Status == StatusSkipped || item.Status == StatusFailed {
		return item
	}
	rp, _ := refpath.Parse(item.Canonical)
	if err := r.ensureTip(rp, item.From, item.Lineage, item.Tip); err != nil {
		item.Status, item.Note = StatusFailed, err.Error()
		return item
	}
	existing, exists, err := r.G.RevParse(item.Target)
	if err != nil {
		item.Status, item.Note = StatusFailed, err.Error()
		return item
	}
	if exists && existing == item.Tip {
		item.Status = StatusInPlace
		return item
	}
	if exists {
		item.Status = StatusSkipped
		item.Note = fmt.Sprintf("already exists at %.7s; not overwritten", existing)
		return item
	}
	if r.Opt.DryRun {
		item.Status = StatusRestored
		return item
	}
	if err := r.G.CreateRef(item.Target, item.Tip); err != nil {
		item.Status, item.Note = StatusFailed, err.Error()
		return item
	}
	item.Status = StatusRestored
	if item.Target == r.headRef {
		item.Note = appendNote(item.Note, "this is the checked-out branch; run 'git reset --hard' to update the working tree")
	}
	return item
}

// fetchInto makes `want` local by fetching `ref` from `remote` into the
// transient mirror namespace, and verifies it actually arrived — the ref may
// have moved since the snapshot was taken.
func (r *Restorer) fetchInto(remote, ref, want string) error {
	if want == "" || r.G.HasObject(want) {
		return nil
	}
	if err := r.G.Fetch(remote, "+"+ref+":"+refpath.MirrorRef(remote, ref)); err != nil {
		return err
	}
	if !r.G.HasObject(want) {
		return fmt.Errorf("object %.7s did not arrive fetching %s from %s (the ref may have moved); rerun restore", want, ref, remote)
	}
	return nil
}

// ensureTip makes the tip's objects local, fetching the lineage's event ref
// (which reaches every historical tip of that lineage) when needed.
func (r *Restorer) ensureTip(rp refpath.RefPath, from, lineage, tip string) error {
	return r.fetchInto(from, rp.EventRef(lineage), tip)
}

// ensureObject fetches one known event tip from whichever remote advertised
// it.
func (r *Restorer) ensureObject(oid string) error {
	if r.G.HasObject(oid) {
		return nil
	}
	src, ok := r.objSource[oid]
	if !ok {
		return fmt.Errorf("no backup remote advertises object %.7s", oid)
	}
	return r.fetchInto(src.remote, src.ref, oid)
}

// ancestry is the oracle Reconcile uses; it fetches the two commits from
// whichever remotes advertised them before asking git.
func (r *Restorer) ancestry(a, b string) (bool, error) {
	for _, oid := range []string{a, b} {
		if err := r.ensureObject(oid); err != nil {
			return false, err
		}
	}
	return r.G.IsAncestor(a, b)
}

// targetRef maps a canonical path to the local ref restore writes: local
// branches under refs/heads/, bridged branches at their remote-tracking
// names, and tags — local or bridged — at refs/tags/ (design §6).
func targetRef(rp refpath.RefPath) string {
	switch {
	case rp.Kind == refpath.Tag:
		return "refs/tags/" + rp.Name
	case rp.Remote == "":
		return "refs/heads/" + rp.Name
	default:
		return "refs/remotes/" + rp.Remote + "/" + rp.Name
	}
}

// eventAt returns the newest event observed at or before cutoff.
func eventAt(log *eventlog.Log, cutoff int64) *eventlog.Event {
	for i := len(log.Events) - 1; i >= 0; i-- {
		if log.Events[i].TS <= cutoff {
			return &log.Events[i]
		}
	}
	return nil
}

func appendNote(existing, note string) string {
	if existing == "" {
		return note
	}
	return existing + "; " + note
}

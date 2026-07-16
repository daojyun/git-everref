// Package eventlog holds the pure heart of everref: parsing a backup
// remote's everref namespace into per-ref event logs, selecting the active
// lineage, and the per-run decision table of design §5.2. Nothing here
// touches git; the backup engine feeds it facts and executes its verdicts.
package eventlog

import (
	"sort"
	"strings"

	"github.com/daojyun/git-everref/internal/refpath"
)

// Action is an event-ref action.
type Action string

const (
	Created Action = "created"
	Deleted Action = "deleted"
)

// Event is one entry in a ref's event log on a backup remote.
type Event struct {
	Name   string // e.g. created_1752566400
	Action Action
	TS     int64
	OID    string
}

// Log is everything recorded for one ref on one backup remote.
type Log struct {
	// Events ascend by timestamp. One writer never reuses a timestamp,
	// but several clones can collide in the same second, so ties order
	// created before deleted, then by name — every reader must select
	// the same active lineage.
	Events  []Event
	Journal string // oid of the journal head, "" when absent
}

// eventLess is the total order of events within one ref's log.
func eventLess(a, b Event) bool {
	if a.TS != b.TS {
		return a.TS < b.TS
	}
	if a.Action != b.Action {
		return a.Action == Created // a same-second tombstone follows its creation
	}
	return a.Name < b.Name
}

// Snapshot is a parsed view of one backup remote's everref namespace,
// keyed by canonical ref path.
type Snapshot struct {
	Logs map[string]*Log
}

func (s *Snapshot) log(canonical string) *Log {
	l, ok := s.Logs[canonical]
	if !ok {
		l = &Log{}
		s.Logs[canonical] = l
	}
	return l
}

// Get returns the log for a canonical path, never nil. The log is stored in
// the snapshot, so state recorded on it during a run is visible to later
// decisions against the same remote.
func (s *Snapshot) Get(canonical string) *Log {
	return s.log(canonical)
}

const (
	headsPrefix   = "refs/heads/everref/"
	tagsPrefix    = "refs/tags/everref/"
	journalPrefix = "refs/heads/everref/journal/"
	journalSuffix = "/journal"
)

// ParseSnapshot builds a Snapshot from a remote's advertised refs
// (ls-remote output). Refs that are not everref entries are ignored.
func ParseSnapshot(refs map[string]string) *Snapshot {
	s := &Snapshot{Logs: make(map[string]*Log)}
	for ref, oid := range refs {
		if strings.HasPrefix(ref, journalPrefix) && strings.HasSuffix(ref, journalSuffix) {
			canonical := ref[len(journalPrefix) : len(ref)-len(journalSuffix)]
			s.log(canonical).Journal = oid
			continue
		}
		for _, prefix := range []string{headsPrefix, tagsPrefix} {
			rest, ok := strings.CutPrefix(ref, prefix)
			if !ok {
				continue
			}
			i := strings.LastIndex(rest, "/")
			if i <= 0 {
				break
			}
			canonical, name := rest[:i], rest[i+1:]
			action, ts, ok := refpath.ParseEvent(name)
			if !ok {
				break
			}
			l := s.log(canonical)
			l.Events = append(l.Events, Event{Name: name, Action: Action(action), TS: ts, OID: oid})
			break
		}
	}
	for _, l := range s.Logs {
		sort.Slice(l.Events, func(i, j int) bool { return eventLess(l.Events[i], l.Events[j]) })
	}
	return s
}

// Active returns the active lineage: the newest created_… not followed by a
// later deleted_… — with total ordering, simply the last event if it is a
// creation (design §5.2).
func (l *Log) Active() *Event {
	if n := len(l.Events); n > 0 && l.Events[n-1].Action == Created {
		return &l.Events[n-1]
	}
	return nil
}

// NextEventName picks a fresh, strictly newer event name. The timestamp is
// the observation time, bumped past any existing event so names never
// collide and lineage order stays monotonic even across skewed clocks.
func (l *Log) NextEventName(a Action, now int64) string {
	ts := now
	if n := len(l.Events); n > 0 && l.Events[n-1].TS >= ts {
		ts = l.Events[n-1].TS + 1
	}
	return refpath.FormatEvent(string(a), ts)
}

// Record folds a freshly written event into the log, keeping it usable for
// later decisions in the same run.
func (l *Log) Record(name string, oid string) {
	action, ts, ok := refpath.ParseEvent(name)
	if !ok {
		return
	}
	for i := range l.Events {
		if l.Events[i].Name == name {
			l.Events[i].OID = oid
			return
		}
	}
	l.Events = append(l.Events, Event{Name: name, Action: Action(action), TS: ts, OID: oid})
	sort.Slice(l.Events, func(i, j int) bool { return eventLess(l.Events[i], l.Events[j]) })
}

// Op is the outcome of the per-run decision for one ref against one backup
// remote.
type Op int

const (
	// OpNone: nothing to write; the backup already reflects the source.
	OpNone Op = iota
	// OpCreate: begin a new lineage at the source tip (first backup,
	// recreation after deletion, or a divergence).
	OpCreate
	// OpFastForward: advance the active lineage to the source tip.
	OpFastForward
	// OpRegress: the source moved backwards to an ancestor; only the
	// journal records it (design §5.2).
	OpRegress
	// OpTombstone: the ref disappeared; freeze the lineage with a
	// deleted_… event at its last observed tip.
	OpTombstone
)

// Facts are the precomputed relations the decision needs. S is the source
// tip, B the active lineage's tip.
type Facts struct {
	SourceExists bool
	HasActive    bool
	SEqualsB     bool
	SInB         bool // S is a proper ancestor of B
	BInS         bool // B is a proper ancestor of S
}

// Decide implements the decision table of design §5.2.
func Decide(f Facts) Op {
	switch {
	case !f.SourceExists && !f.HasActive:
		return OpNone
	case !f.SourceExists:
		return OpTombstone
	case !f.HasActive:
		return OpCreate
	case f.SEqualsB:
		return OpNone
	case f.BInS:
		return OpFastForward
	case f.SInB:
		return OpRegress
	default:
		return OpCreate
	}
}

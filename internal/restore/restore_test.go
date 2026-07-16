package restore

import (
	"testing"

	"github.com/daojyun/git-everref/internal/eventlog"
	"github.com/daojyun/git-everref/internal/refpath"
)

// fakeAncestry answers from an explicit ancestor set; a==b is always true.
func fakeAncestry(pairs map[[2]string]bool) Ancestry {
	return func(a, b string) (bool, error) {
		if a == b {
			return true, nil
		}
		return pairs[[2]string{a, b}], nil
	}
}

func mkLog(journal string, events ...eventlog.Event) *eventlog.Log {
	l := &eventlog.Log{Journal: journal}
	for _, e := range events {
		l.Record(e.Name, e.OID)
	}
	return l
}

func ev(name, oid string) eventlog.Event { return eventlog.Event{Name: name, OID: oid} }

func zeroDepth(RemoteLog) int { return 0 }

// reconcileWinner reconciles and, when compatible, picks the winner the way
// the restorer does (with a constant journal depth).
func reconcileWinner(t *testing.T, logs []RemoteLog, anc Ancestry) (RemoteLog, bool) {
	t.Helper()
	dominators, err := Reconcile(logs, anc, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(dominators) == 0 {
		return RemoteLog{}, false
	}
	return pickWinner(dominators, zeroDepth), true
}

func TestReconcileStaleSubsetMerges(t *testing.T) {
	anc := fakeAncestry(map[[2]string]bool{{"old", "new"}: true})

	full := mkLog("j", ev("created_100", "frozen"), ev("created_200", "new"))
	stale := mkLog("", ev("created_100", "frozen"), ev("created_200", "old")) // same lineage, ancestral tip
	older := mkLog("", ev("created_100", "frozen"))                           // fewer events
	empty := mkLog("")                                                        // remote never saw the ref

	win, ok := reconcileWinner(t, []RemoteLog{
		{"stale", stale}, {"full", full}, {"older", older}, {"empty", empty},
	}, anc)
	if !ok {
		t.Fatal("legitimate staleness reported as conflict")
	}
	if win.Remote != "full" {
		t.Fatalf("winner = %q, want full", win.Remote)
	}
}

func TestReconcileLateLinkedRemoteMerges(t *testing.T) {
	// A remote linked later records the same history under its own lineage
	// name; its tip is contained in the fuller remote's lineage, so this
	// must merge, not conflict (design §6.1).
	anc := fakeAncestry(map[[2]string]bool{{"mid", "new"}: true})
	full := mkLog("j", ev("created_100", "frozen"), ev("created_200", "new"))
	late := mkLog("j2", ev("created_150", "mid"))

	win, ok := reconcileWinner(t, []RemoteLog{{"late", late}, {"full", full}}, anc)
	if !ok || win.Remote != "full" {
		t.Fatalf("late-linked remote: win=%q ok=%v, want full/true", win.Remote, ok)
	}
}

func TestReconcileSameNameCoincidenceMerges(t *testing.T) {
	// Timestamp-bumped names can collide across remotes: the same event
	// name may pin unrelated commits on two remotes without any real
	// disagreement. Names must play no part — containment decides.
	anc := fakeAncestry(map[[2]string]bool{{"b2tip", "trunk"}: true})
	full := mkLog("j", ev("created_100", "raceA"), ev("created_101", "trunk"))
	other := mkLog("", ev("created_100", "b2tip")) // full has created_100 too, at an unrelated commit
	win, ok := reconcileWinner(t, []RemoteLog{{"other", other}, {"full", full}}, anc)
	if !ok || win.Remote != "full" {
		t.Fatalf("coincidental name collision: win=%q ok=%v, want full/true", win.Remote, ok)
	}
}

func TestReconcileTombstonesAtDifferentTips(t *testing.T) {
	// One remote missed a fast-forward (A→B) while offline, then both saw
	// the deletion: b1 tombstones at B, b2 at A. The two views describe
	// the same death after watching different amounts of history and must
	// merge toward the fuller one — permanently wedging here would leave
	// every future multi-remote restore behind --remote.
	anc := fakeAncestry(map[[2]string]bool{{"A", "B"}: true})
	b1 := mkLog("j", ev("created_10", "B"), ev("deleted_20", "B"))
	b2 := mkLog("j", ev("created_10", "A"), ev("deleted_20", "A"))
	win, ok := reconcileWinner(t, []RemoteLog{{"b2", b2}, {"b1", b1}}, anc)
	if !ok || win.Remote != "b1" {
		t.Fatalf("different-tip tombstones: win=%q ok=%v, want b1/true", win.Remote, ok)
	}
}

func TestReconcileRecreationAtSameTip(t *testing.T) {
	// zbackup saw the full lifecycle including a recreation at the very
	// same tip; abackup missed the recreation. The richer view must win —
	// otherwise restore reports a live branch as deleted.
	anc := fakeAncestry(nil)
	abackup := mkLog("j", ev("created_10", "A"), ev("deleted_20", "A"))
	zbackup := mkLog("j", ev("created_10", "A"), ev("deleted_20", "A"), ev("created_30", "A"))
	win, ok := reconcileWinner(t, []RemoteLog{{"abackup", abackup}, {"zbackup", zbackup}}, anc)
	if !ok || win.Remote != "zbackup" {
		t.Fatalf("recreation at same tip: win=%q ok=%v, want zbackup/true", win.Remote, ok)
	}
	if win.Log.Active() == nil {
		t.Fatal("winner must report the ref active")
	}
}

func TestReconcileStaleDeathNeverAbsorbsFresherActivity(t *testing.T) {
	// Y was linked after the recreation: its activity is newer than X's
	// terminal deletion. X must not dominate (it would report a live ref
	// deleted); the resulting conflict is transient — the next run on X
	// records the recreation and heals it.
	anc := fakeAncestry(nil)
	x := mkLog("j", ev("created_10", "A"), ev("deleted_20", "A"))
	y := mkLog("j", ev("created_30", "A"))
	dominators, err := Reconcile([]RemoteLog{{"x", x}, {"y", y}}, anc, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(dominators) != 0 {
		t.Fatalf("stale death absorbed fresher activity: dominators=%v", dominators)
	}

	// Equal timestamps are ambiguous by design: same-second bursts bump
	// event names ahead of the clock, so a tombstone at ts20 may have been
	// observed before activity also stamped ts20 on another remote.
	y = mkLog("j", ev("created_20", "A"))
	if doms, _ := Reconcile([]RemoteLog{{"x", x}, {"y", y}}, anc, false); len(doms) != 0 {
		t.Fatalf("equal-timestamp death/activity must be ambiguous: dominators=%v", doms)
	}

	// The mirror case — activity observed strictly before the death —
	// merges: the ref really did die after Y went offline.
	y = mkLog("j", ev("created_15", "A"))
	win, ok := reconcileWinner(t, []RemoteLog{{"x", x}, {"y", y}}, anc)
	if !ok || win.Remote != "x" {
		t.Fatalf("death after activity: win=%q ok=%v, want x/true", win.Remote, ok)
	}
}

func TestReconcileConflicts(t *testing.T) {
	anc := fakeAncestry(nil) // nothing is an ancestor of anything else

	// Unrelated active tips.
	a := mkLog("", ev("created_100", "aaa"))
	b := mkLog("", ev("created_100", "bbb"))
	if doms, err := Reconcile([]RemoteLog{{"a", a}, {"b", b}}, anc, false); err != nil || len(doms) != 0 {
		t.Fatalf("unrelated lineages must conflict: doms=%v err=%v", doms, err)
	}

	// A frozen lineage one remote pins that the other's tips do not contain.
	a = mkLog("", ev("created_100", "aaa"), ev("created_200", "tip"))
	b = mkLog("", ev("created_100", "xxx"), ev("created_200", "tip"))
	if doms, _ := Reconcile([]RemoteLog{{"a", a}, {"b", b}}, anc, false); len(doms) != 0 {
		t.Fatal("differing frozen lineages must conflict")
	}

	// A remote without the tombstone the other has is merely stale — the
	// tombstone-bearing log wins (design §6.1: "fewer events").
	a = mkLog("", ev("created_100", "aaa"), ev("deleted_200", "aaa"))
	b = mkLog("", ev("created_100", "aaa"))
	win, ok := reconcileWinner(t, []RemoteLog{{"a", a}, {"b", b}}, anc)
	if !ok || win.Remote != "a" {
		t.Fatalf("missing tombstone must merge toward the fuller log: win=%q ok=%v", win.Remote, ok)
	}
}

func TestPickWinner(t *testing.T) {
	rich := RemoteLog{"rich", mkLog("", ev("created_1", "a"), ev("deleted_2", "a"), ev("created_3", "a"))}
	poor := RemoteLog{"aaa-poor", mkLog("jx", ev("created_1", "a"), ev("deleted_2", "a"))}
	if w := pickWinner([]RemoteLog{poor, rich}, zeroDepth); w.Remote != "rich" {
		t.Fatalf("event richness must beat journal presence and name: %q", w.Remote)
	}

	withJ := RemoteLog{"zz-journal", mkLog("j1", ev("created_1", "a"))}
	noJ := RemoteLog{"aa-bare", mkLog("", ev("created_1", "a"))}
	if w := pickWinner([]RemoteLog{noJ, withJ}, zeroDepth); w.Remote != "zz-journal" {
		t.Fatalf("journal presence must beat name: %q", w.Remote)
	}

	shallow := RemoteLog{"aa-shallow", mkLog("j-s", ev("created_1", "a"))}
	deep := RemoteLog{"zz-deep", mkLog("j-d", ev("created_1", "a"))}
	depth := func(rl RemoteLog) int {
		if rl.Log.Journal == "j-d" {
			return 9
		}
		return 2
	}
	if w := pickWinner([]RemoteLog{shallow, deep}, depth); w.Remote != "zz-deep" {
		t.Fatalf("journal depth must beat name: %q", w.Remote)
	}
}

func TestReconcileTagObjectsAreExact(t *testing.T) {
	// Two different annotated tag objects at the SAME commit: ancestry
	// would peel both to that commit and call them mutually contained,
	// silently merging a genuine disagreement. Tag reconciliation must
	// compare object identity only.
	anc := func(a, b string) (bool, error) { return true, nil } // the peeled commits are related
	a := mkLog("", ev("created_100", "tag-obj-one"))
	b := mkLog("", ev("created_100", "tag-obj-two"))
	doms, err := Reconcile([]RemoteLog{{"a", a}, {"b", b}}, anc, true)
	if err != nil || len(doms) != 0 {
		t.Fatalf("divergent annotated tags must conflict: doms=%v err=%v", doms, err)
	}

	// A stale tag view merges without ancestry: lineage tips never move,
	// so its tips match the fuller view exactly.
	stale := mkLog("", ev("created_100", "obj-x"))
	full := mkLog("j", ev("created_100", "obj-x"), ev("created_200", "obj-y"))
	doms, err = Reconcile([]RemoteLog{{"stale", stale}, {"full", full}}, anc, true)
	if err != nil || len(doms) != 1 || doms[0].Remote != "full" {
		t.Fatalf("stale tag view must merge exactly: doms=%v err=%v", doms, err)
	}

	// A missed retag-then-delete still merges: rule 1 passes exactly, and
	// the tombstone tolerance may then use peeled ancestry ("obj-x died
	// no later than obj-y").
	anc2 := fakeAncestry(map[[2]string]bool{{"obj-x", "obj-y"}: true})
	staleDel := mkLog("", ev("created_100", "obj-x"), ev("deleted_150", "obj-x"))
	fullDel := mkLog("j", ev("created_100", "obj-x"), ev("created_160", "obj-y"), ev("deleted_200", "obj-y"))
	doms, err = Reconcile([]RemoteLog{{"staleDel", staleDel}, {"fullDel", fullDel}}, anc2, true)
	if err != nil || len(doms) != 1 || doms[0].Remote != "fullDel" {
		t.Fatalf("missed retag-then-delete must merge: doms=%v err=%v", doms, err)
	}
}

func TestReconcileEqualPrefersJournal(t *testing.T) {
	anc := fakeAncestry(nil)
	a := mkLog("", ev("created_100", "tip"))
	b := mkLog("jhead", ev("created_100", "tip"))
	win, ok := reconcileWinner(t, []RemoteLog{{"a", a}, {"b", b}}, anc)
	if !ok || win.Remote != "b" {
		t.Fatalf("equal logs must prefer the remote with a journal; got %q", win.Remote)
	}
}

func TestEventAt(t *testing.T) {
	log := mkLog("",
		ev("created_100", "aaa"),
		ev("deleted_200", "aaa"),
		ev("created_300", "bbb"),
	)
	if got := eventAt(log, 50); got != nil {
		t.Fatalf("before any event: %+v", got)
	}
	if got := eventAt(log, 150); got == nil || got.Name != "created_100" {
		t.Fatalf("mid-life: %+v", got)
	}
	if got := eventAt(log, 250); got == nil || got.Name != "deleted_200" {
		t.Fatalf("while deleted: %+v", got)
	}
	if got := eventAt(log, 999); got == nil || got.Name != "created_300" {
		t.Fatalf("after recreation: %+v", got)
	}
}

func TestTargetRef(t *testing.T) {
	cases := map[string]string{
		"heads/main":             "refs/heads/main",
		"remotes/origin/main":    "refs/remotes/origin/main",
		"tags/v1":                "refs/tags/v1",
		"remotes/origin/tags/v1": "refs/tags/v1",
	}
	for canonical, want := range cases {
		rp := mustParse(t, canonical)
		if got := targetRef(rp); got != want {
			t.Errorf("targetRef(%s) = %q, want %q", canonical, got, want)
		}
	}
}

func mustParse(t *testing.T, canonical string) refpath.RefPath {
	t.Helper()
	rp, err := refpath.Parse(canonical)
	if err != nil {
		t.Fatal(err)
	}
	return rp
}

package eventlog

import (
	"testing"
)

func TestParseSnapshot(t *testing.T) {
	refs := map[string]string{
		"refs/heads/everref/heads/main/created_100":              "aaa",
		"refs/heads/everref/heads/main/created_200":              "bbb",
		"refs/heads/everref/heads/main/deleted_300":              "bbb",
		"refs/heads/everref/journal/heads/main/journal":          "jjj",
		"refs/heads/everref/heads/main/sub/created_150":          "ccc", // nested branch name
		"refs/heads/everref/remotes/origin/main/created_100":     "ddd",
		"refs/tags/everref/tags/v1/created_100":                  "eee",
		"refs/tags/everref/remotes/origin/tags/v2/created_100":   "fff",
		"refs/heads/everref/journal/remotes/origin/main/journal": "ggg",
		"refs/heads/main":                            "zzz", // not an everref ref
		"refs/heads/everref":                         "zzz", // degenerate; ignored
		"refs/tags/some-tag":                         "zzz",
		"refs/heads/everref/heads/main/not_an_event": "zzz",
	}
	s := ParseSnapshot(refs)

	main := s.Get("heads/main")
	if len(main.Events) != 3 {
		t.Fatalf("heads/main events = %d, want 3", len(main.Events))
	}
	if main.Journal != "jjj" {
		t.Errorf("heads/main journal = %q", main.Journal)
	}
	if main.Active() != nil {
		t.Errorf("heads/main should be inactive (last event deleted)")
	}
	for i, want := range []int64{100, 200, 300} {
		if main.Events[i].TS != want {
			t.Errorf("event %d ts = %d, want %d", i, main.Events[i].TS, want)
		}
	}

	sub := s.Get("heads/main/sub")
	if len(sub.Events) != 1 || sub.Events[0].OID != "ccc" {
		t.Fatalf("heads/main/sub parsed wrong: %+v", sub.Events)
	}
	if a := sub.Active(); a == nil || a.Name != "created_150" {
		t.Fatalf("heads/main/sub active = %+v", sub.Active())
	}

	if s.Get("remotes/origin/main").Journal != "ggg" {
		t.Errorf("bridged journal missing")
	}
	if len(s.Get("tags/v1").Events) != 1 || len(s.Get("remotes/origin/tags/v2").Events) != 1 {
		t.Errorf("tag events missing")
	}
	if len(s.Get("heads/main/not").Events) != 0 {
		t.Errorf("non-event leaf parsed as event")
	}
}

func TestActiveAfterRecreation(t *testing.T) {
	l := &Log{}
	l.Record("created_100", "aaa")
	l.Record("deleted_200", "aaa")
	if l.Active() != nil {
		t.Fatal("deleted ref should be inactive")
	}
	l.Record("created_300", "bbb")
	if a := l.Active(); a == nil || a.OID != "bbb" || a.Name != "created_300" {
		t.Fatalf("recreated ref active = %+v", a)
	}
}

func TestNextEventNameMonotonic(t *testing.T) {
	l := &Log{}
	if got := l.NextEventName(Created, 500); got != "created_500" {
		t.Fatalf("empty log: %q", got)
	}
	l.Record("created_500", "aaa")
	// Same second: bumped past the existing event.
	if got := l.NextEventName(Created, 500); got != "created_501" {
		t.Fatalf("same-second bump: %q", got)
	}
	// Clock skew backwards: still strictly newer than every existing event.
	if got := l.NextEventName(Deleted, 400); got != "deleted_501" {
		t.Fatalf("skew bump: %q", got)
	}
	// Normal passage of time: observation time wins.
	if got := l.NextEventName(Created, 900); got != "created_900" {
		t.Fatalf("normal: %q", got)
	}
}

// TestEqualTimestampDeterminism: several clones can write events in the same
// second; every reader must order them identically or the active lineage
// flaps between runs. Ties order created before deleted, then by name.
func TestEqualTimestampDeterminism(t *testing.T) {
	build := func(names ...string) *Log {
		l := &Log{}
		for _, n := range names {
			l.Record(n, "oid-"+n)
		}
		return l
	}
	a := build("created_99", "created_100", "deleted_100")
	b := build("deleted_100", "created_100", "created_99")
	for i := range a.Events {
		if a.Events[i].Name != b.Events[i].Name {
			t.Fatalf("insertion order changed event order: %v vs %v", a.Events, b.Events)
		}
	}
	if a.Active() != nil || b.Active() != nil {
		t.Errorf("same-second tombstone must close the lineage deterministically")
	}

	// ParseSnapshot orders the same way despite map randomisation.
	for i := 0; i < 20; i++ {
		s := ParseSnapshot(map[string]string{
			"refs/heads/everref/heads/x/created_100": "aaa",
			"refs/heads/everref/heads/x/deleted_100": "aaa",
			"refs/heads/everref/heads/x/created_99":  "bbb",
		})
		if s.Get("heads/x").Active() != nil {
			t.Fatalf("iteration %d: active lineage flapped", i)
		}
	}
}

func TestSnapshotGetIsStateful(t *testing.T) {
	s := ParseSnapshot(map[string]string{})
	s.Get("heads/main").Record("created_1", "aaa")
	if got := s.Get("heads/main"); len(got.Events) != 1 {
		t.Fatal("state recorded through Get was lost")
	}
}

// TestDecide pins the decision table of design §5.2 row by row.
func TestDecide(t *testing.T) {
	cases := []struct {
		name string
		f    Facts
		want Op
	}{
		{"never existed, no log", Facts{}, OpNone},
		{"first backup", Facts{SourceExists: true}, OpCreate},
		{"recreated after deletion (no active lineage)", Facts{SourceExists: true, HasActive: false}, OpCreate},
		{"up to date", Facts{SourceExists: true, HasActive: true, SEqualsB: true}, OpNone},
		{"advanced", Facts{SourceExists: true, HasActive: true, BInS: true}, OpFastForward},
		{"reset backwards", Facts{SourceExists: true, HasActive: true, SInB: true}, OpRegress},
		{"diverged", Facts{SourceExists: true, HasActive: true}, OpCreate},
		{"deleted", Facts{SourceExists: false, HasActive: true}, OpTombstone},
	}
	for _, c := range cases {
		if got := Decide(c.f); got != c.want {
			t.Errorf("%s: Decide(%+v) = %v, want %v", c.name, c.f, got, c.want)
		}
	}
}

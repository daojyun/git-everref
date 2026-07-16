package journal

import "testing"

func TestMessageRoundTrip(t *testing.T) {
	in := Entry{
		Action:  "fast-forward",
		Ref:     "heads/main",
		Lineage: "created_1752566400",
		Tip:     "abc123def456",
	}
	got, ok := ParseMessage(in.Message())
	if !ok {
		t.Fatal("own message not recognised")
	}
	if got != in {
		t.Fatalf("round trip: got %+v, want %+v", got, in)
	}
}

func TestParseDump(t *testing.T) {
	e1 := Entry{Action: "created", Ref: "heads/main", Lineage: "created_100", Tip: "aaa"}
	e2 := Entry{Action: "fast-forward", Ref: "heads/main", Lineage: "created_100", Tip: "bbb"}
	dump := "200\x00" + e2.Message() + "\x1e" +
		"150\x00" + "some foreign commit\n" + "\x1e" + // skipped, not ours
		"100\x00" + e1.Message() + "\x1e"
	got := ParseDump(dump)
	if len(got) != 2 {
		t.Fatalf("entries = %d, want 2 (foreign skipped)", len(got))
	}
	if got[0].When != 200 || got[0].Entry != e2 || got[1].When != 100 || got[1].Entry != e1 {
		t.Fatalf("parsed: %+v", got)
	}
}

func TestParseMessageRejectsForeignCommits(t *testing.T) {
	for _, msg := range []string{
		"",
		"fix: a normal commit\n\nSigned-off-by: someone <x@y>\n",
		"Everref-Ref: heads/main\n", // entry without action/tip is not ours
	} {
		if _, ok := ParseMessage(msg); ok {
			t.Errorf("ParseMessage(%q) unexpectedly ok", msg)
		}
	}
}

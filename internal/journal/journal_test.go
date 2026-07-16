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

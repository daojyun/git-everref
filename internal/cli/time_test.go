package cli

import (
	"testing"
	"time"
)

// The contract between log's human output and restore --at: log prints
// local time (eventTime), --at reads zone-less input as local time, so a
// timestamp carried from one to the other names the same moment.
func TestEventTimeRoundTripsThroughParseAt(t *testing.T) {
	ts := int64(1784111717)

	got, err := parseAt(eventTime(ts))
	if err != nil {
		t.Fatalf("parseAt(eventTime): %v", err)
	}
	if got.Unix() != ts {
		t.Errorf("full RFC3339 round trip = %d, want %d", got.Unix(), ts)
	}

	// The retyping case that motivated printing local time: a user copies
	// the date and clock but drops the zone suffix.
	retyped := time.Unix(ts, 0).Format("2006-01-02 15:04:05")
	got, err = parseAt(retyped)
	if err != nil {
		t.Fatalf("parseAt(%q): %v", retyped, err)
	}
	if got.Unix() != ts {
		t.Errorf("zone-less retype = %d, want %d (shifted by the UTC offset?)", got.Unix(), ts)
	}
}

func TestParseAtFormats(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
	}{
		{"@1784111717", 1784111717},
		{"1784111717", 1784111717},
		{"2026-07-16T00:00:00Z", 1784160000},
		{"2026-07-16T08:00:00+08:00", 1784160000},
	} {
		got, err := parseAt(tc.in)
		if err != nil {
			t.Errorf("parseAt(%q): %v", tc.in, err)
			continue
		}
		if got.Unix() != tc.want {
			t.Errorf("parseAt(%q) = %d, want %d", tc.in, got.Unix(), tc.want)
		}
	}
	// Zone-less layouts are local by design; assert against the same rule.
	loc, err := parseAt("2026-07-16 08:00")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 7, 16, 8, 0, 0, 0, time.Local).Unix()
	if loc.Unix() != want {
		t.Errorf("zone-less input parsed as %d, want local %d", loc.Unix(), want)
	}
	if _, err := parseAt("not-a-time"); err == nil {
		t.Error("garbage accepted")
	}
}

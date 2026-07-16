package refpath

import (
	"strings"
	"testing"
)

func TestParseCanonicalRoundTrip(t *testing.T) {
	cases := []struct {
		in   string
		want RefPath
	}{
		{"heads/main", RefPath{Kind: Branch, Name: "main"}},
		{"heads/main/sub", RefPath{Kind: Branch, Name: "main/sub"}},
		{"tags/v1.0", RefPath{Kind: Tag, Name: "v1.0"}},
		{"remotes/origin/main", RefPath{Remote: "origin", Kind: Branch, Name: "main"}},
		{"remotes/origin/feature/x", RefPath{Remote: "origin", Kind: Branch, Name: "feature/x"}},
		{"remotes/origin/tags/v1", RefPath{Remote: "origin", Kind: Tag, Name: "v1"}},
	}
	for _, c := range cases {
		got, err := Parse(c.in)
		if err != nil {
			t.Fatalf("Parse(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("Parse(%q) = %+v, want %+v", c.in, got, c.want)
		}
		if got.Canonical() != c.in {
			t.Errorf("Canonical(%+v) = %q, want %q", got, got.Canonical(), c.in)
		}
	}
}

func TestParseRejectsMalformed(t *testing.T) {
	for _, in := range []string{"", "heads", "tags", "remotes", "remotes/origin", "remotes/origin/tags", "heads//x", "branches/main", "main"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) unexpectedly succeeded", in)
		}
	}
}

func TestNamespaceLayout(t *testing.T) {
	local, _ := Parse("heads/main")
	if got, want := local.EventDir(), "refs/heads/everref/heads/main"; got != want {
		t.Errorf("EventDir = %q, want %q", got, want)
	}
	if got, want := local.JournalRef(), "refs/heads/everref/journal/heads/main/journal"; got != want {
		t.Errorf("JournalRef = %q, want %q", got, want)
	}
	if got, want := local.EventRef("created_1"), "refs/heads/everref/heads/main/created_1"; got != want {
		t.Errorf("EventRef = %q, want %q", got, want)
	}

	bridgedTag, _ := Parse("remotes/origin/tags/v1")
	if got, want := bridgedTag.EventDir(), "refs/tags/everref/remotes/origin/tags/v1"; got != want {
		t.Errorf("bridged tag EventDir = %q, want %q", got, want)
	}
	// Journals always live under refs/heads/ — refs/tags/ refuses in-place
	// updates, and journals must fast-forward on every append (design §5.3).
	if !strings.HasPrefix(bridgedTag.JournalRef(), "refs/heads/everref/journal/") {
		t.Errorf("tag journal not under refs/heads/: %q", bridgedTag.JournalRef())
	}
	if !strings.HasPrefix(bridgedTag.SourceRef(), "refs/everref/mirror/") {
		t.Errorf("bridged tag source not in mirror namespace: %q", bridgedTag.SourceRef())
	}
}

func TestReservedComponents(t *testing.T) {
	for _, name := range []string{"journal", "a/journal", "journal/b", "created_1752566400", "x/deleted_0/y"} {
		if CheckName(name) == nil {
			t.Errorf("CheckName(%q) accepted a reserved component", name)
		}
	}
	for _, name := range []string{"main", "created_", "created_x", "journal2", "my-journal", "recreated_5", "feature/created"} {
		if err := CheckName(name); err != nil {
			t.Errorf("CheckName(%q) = %v, want nil", name, err)
		}
	}
}

func TestEventNames(t *testing.T) {
	if got := FormatEvent("created", 1752566400); got != "created_1752566400" {
		t.Fatalf("FormatEvent = %q", got)
	}
	action, ts, ok := ParseEvent("deleted_1752912000")
	if !ok || action != "deleted" || ts != 1752912000 {
		t.Fatalf("ParseEvent = %q %d %v", action, ts, ok)
	}
	for _, bad := range []string{"created", "created_", "made_5", "created_5x", ""} {
		if _, _, ok := ParseEvent(bad); ok {
			t.Errorf("ParseEvent(%q) unexpectedly ok", bad)
		}
	}
}

func TestResolve(t *testing.T) {
	branches := map[string]bool{"main": true, "origin/oops": true}
	rs := Resolver{
		LocalBranchExists: func(n string) (bool, error) { return branches[n], nil },
		RemoteNames:       []string{"origin", "backup"},
	}

	got, err := rs.Resolve("main")
	if err != nil || got.Canonical() != "heads/main" {
		t.Fatalf("Resolve(main) = %v, %v", got, err)
	}
	got, err = rs.Resolve("origin/main")
	if err != nil || got.Canonical() != "remotes/origin/main" {
		t.Fatalf("Resolve(origin/main) = %v, %v", got, err)
	}
	got, err = rs.Resolve("origin/tags/v1")
	if err != nil || got.Canonical() != "remotes/origin/tags/v1" {
		t.Fatalf("Resolve(origin/tags/v1) = %v, %v", got, err)
	}
	// Canonical and fully qualified forms pass through.
	for _, in := range []string{"heads/main", "refs/heads/main"} {
		got, err = rs.Resolve(in)
		if err != nil || got.Canonical() != "heads/main" {
			t.Fatalf("Resolve(%q) = %v, %v", in, got, err)
		}
	}
	// A local branch that shadows a remote name is ambiguous (design §7).
	if _, err = rs.Resolve("origin/oops"); err == nil {
		t.Fatal("Resolve(origin/oops) should be ambiguous")
	}
	if _, err = rs.Resolve("nope"); err == nil {
		t.Fatal("Resolve(nope) should fail")
	}
}

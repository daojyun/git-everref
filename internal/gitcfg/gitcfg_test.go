package gitcfg

import (
	"fmt"
	"strings"
	"testing"

	"github.com/daojyun/git-everref/internal/refpath"
)

func kv(k, v string) [2]string { return [2]string{k, v} }

func TestParse(t *testing.T) {
	entries := [][2]string{
		kv("everref.heads/main.remote", "backup"),
		kv("everref.heads/main.remote", "offsite"),
		kv("everref.heads/main.trigger", "post-commit"),
		kv("everref.heads/main.schedule", "hourly"),
		kv("everref.remotes/origin/main.remote", "backup"),
		kv("everref.remotes/origin/main.trigger", "reference-transaction"),
		kv("everref.remotes/origin/main.schedule", "*:0/15"),
		kv("core.editor", "vim"), // foreign keys are ignored
	}
	cfg, err := Parse(entries, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Refs) != 2 {
		t.Fatalf("refs = %d, want 2", len(cfg.Refs))
	}
	main := cfg.Get("heads/main")
	if main == nil {
		t.Fatal("heads/main missing")
	}
	if fmt.Sprint(main.Remotes) != "[backup offsite]" {
		t.Errorf("remotes = %v", main.Remotes)
	}
	if fmt.Sprint(main.Triggers) != "[post-commit]" || main.Schedule != "hourly" {
		t.Errorf("triggers/schedule = %v %q", main.Triggers, main.Schedule)
	}
	bridged := cfg.Get("remotes/origin/main")
	if bridged == nil || bridged.Path.Remote != "origin" || bridged.Schedule != "*:0/15" {
		t.Errorf("bridged = %+v", bridged)
	}
	if fmt.Sprint(bridged.Triggers) != "[reference-transaction]" {
		t.Errorf("bridged triggers = %v", bridged.Triggers)
	}
}

func TestParseResolvesShortSections(t *testing.T) {
	resolve := func(sub string) (refpath.RefPath, error) {
		if sub == "main" {
			return refpath.RefPath{Kind: refpath.Branch, Name: "main"}, nil
		}
		return refpath.RefPath{}, fmt.Errorf("unknown %q", sub)
	}
	cfg, err := Parse([][2]string{kv("everref.main.remote", "backup")}, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Get("heads/main") == nil {
		t.Fatal("short section not resolved to heads/main")
	}

	// The same ref spelled two ways is rejected, never merged (design §7).
	_, err = Parse([][2]string{
		kv("everref.main.remote", "backup"),
		kv("everref.heads/main.remote", "offsite"),
	}, resolve)
	if err == nil || !strings.Contains(err.Error(), "two ways") {
		t.Fatalf("duplicate spelling not rejected: %v", err)
	}
}

func TestParseRejectsBadValues(t *testing.T) {
	cases := [][][2]string{
		{kv("everref.heads/main.trigger", "post-merge")},                                          // unsupported hook
		{kv("everref.heads/main.trigger", "reference-transaction")},                               // bridged-only trigger on a local branch
		{kv("everref.remotes/origin/main.trigger", "post-commit")},                                // local-only trigger on a bridged branch
		{kv("everref.tags/v1.trigger", "post-commit")},                                            // tags carry no triggers
		{kv("everref.heads/main.schedule", "hourly"), kv("everref.heads/main.schedule", "daily")}, // two cadences
		{kv("everref.heads/main.frequency", "often")},                                             // unknown key
		{kv("everref.nonsense.remote", "backup")},                                                 // unresolvable section
		{kv("everref.heads/main.remote", "")},                                                     // empty remote (valueless key)
		{kv("everref.heads/main.schedule", "")},                                                   // empty schedule
	}
	for i, entries := range cases {
		if _, err := Parse(entries, nil); err == nil {
			t.Errorf("case %d: bad config accepted", i)
		}
	}
}

func TestParseDuplicateValuesCollapse(t *testing.T) {
	cfg, err := Parse([][2]string{
		kv("everref.heads/main.remote", "backup"),
		kv("everref.heads/main.remote", "backup"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Get("heads/main").Remotes; len(got) != 1 {
		t.Fatalf("remotes = %v, want one", got)
	}
}

package reconcile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/daojyun/git-everref/internal/gitcfg"
	"github.com/daojyun/git-everref/internal/refpath"
)

func mkProtected(canonical string, triggers []string, schedule string) *gitcfg.Protected {
	rp, err := refpath.Parse(canonical)
	if err != nil {
		panic(err)
	}
	return &gitcfg.Protected{Path: rp, Remotes: []string{"backup"}, Triggers: triggers, Schedule: schedule}
}

func TestDesire(t *testing.T) {
	cfg := &gitcfg.Config{Refs: []*gitcfg.Protected{
		mkProtected("heads/main", []string{"post-commit"}, "hourly"),
		mkProtected("heads/dev", []string{"post-commit", "pre-push"}, ""),
		mkProtected("remotes/origin/main", []string{"reference-transaction"}, "hourly"), // same cadence: one timer
		mkProtected("remotes/origin/dev", []string{"post-commit"}, "*:0/15"),            // ignored: local-only event on a bridged ref
		mkProtected("heads/stray", []string{"reference-transaction"}, ""),               // ignored: bridged-only event on a local ref
	}}
	d := Desire(cfg)
	if got, want := strings.Join(d.HookEvents, ","), "post-commit,pre-push,reference-transaction"; got != want {
		t.Errorf("hook events = %q, want %q", got, want)
	}
	// A trigger outside its ref kind's meaningful set is never materialised
	// (§2.1, §8.1).
	if got, want := strings.Join(d.Schedules, ","), "*:0/15,hourly"; got != want {
		t.Errorf("schedules = %q, want %q", got, want)
	}
}

func TestHookBlockQuotesHostileExePaths(t *testing.T) {
	block := HookBlock("post-commit", `/we ird/$HOME/it's/everref`)
	want := `'/we ird/$HOME/it'\''s/everref' run --trigger post-commit`
	if !strings.Contains(block, want) {
		t.Errorf("exe path not rendered as a single-quoted shell word:\n%s", block)
	}
}

func TestHookBlockLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "post-commit")
	block := HookBlock("post-commit", "/usr/bin/everref")

	// Fresh install creates an executable script.
	changed, err := EnsureBlock(path, block)
	if err != nil || !changed {
		t.Fatalf("install: changed=%v err=%v", changed, err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode()&0o111 == 0 {
		t.Fatalf("hook not executable: %v %v", st.Mode(), err)
	}

	// Idempotent: a second pass changes nothing.
	if changed, err = EnsureBlock(path, block); err != nil || changed {
		t.Fatalf("re-install must be a no-op: changed=%v err=%v", changed, err)
	}

	// A drifted block (e.g. the binary moved) is rewritten in place.
	moved := HookBlock("post-commit", "/new/home/everref")
	if changed, err = EnsureBlock(path, moved); err != nil || !changed {
		t.Fatalf("refresh: changed=%v err=%v", changed, err)
	}
	content, _ := os.ReadFile(path)
	if !strings.Contains(string(content), "/new/home/everref") || strings.Contains(string(content), "/usr/bin/everref") {
		t.Fatalf("block not replaced:\n%s", content)
	}

	// Removal of an everref-only hook deletes the file.
	if changed, err = RemoveBlock(path); err != nil || !changed {
		t.Fatalf("remove: changed=%v err=%v", changed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("everref-only hook file should be deleted")
	}
}

func TestHookBlockPreservesForeignContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pre-push")
	custom := "#!/bin/sh\necho my own hook\n"
	if err := os.WriteFile(path, []byte(custom), 0o755); err != nil {
		t.Fatal(err)
	}
	block := HookBlock("pre-push", "/usr/bin/everref")

	if err := CheckAppendable(path, block); err != nil {
		t.Fatalf("shell hook reported unappendable: %v", err)
	}
	if _, err := EnsureBlock(path, block); err != nil {
		t.Fatal(err)
	}
	content, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(content), custom) {
		t.Fatalf("existing content disturbed:\n%s", content)
	}
	if !strings.Contains(string(content), blockBegin) {
		t.Fatal("block missing after append")
	}

	// Removal strips only the marked block.
	if _, err := RemoveBlock(path); err != nil {
		t.Fatal(err)
	}
	content, _ = os.ReadFile(path)
	if got := string(content); got != custom {
		t.Fatalf("custom hook not preserved verbatim: %q", got)
	}
}

func TestHookBlockRefusesNonShellHooks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "post-commit")
	if err := os.WriteFile(path, []byte("#!/usr/bin/env python3\nprint('hi')\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	block := HookBlock("post-commit", "/usr/bin/everref")

	err := CheckAppendable(path, block)
	var ua *UnappendableError
	if err == nil {
		t.Fatal("python hook accepted")
	}
	if !asUnappendable(err, &ua) || !strings.Contains(ua.Block, blockBegin) {
		t.Fatalf("error must carry the block for manual merging: %v", err)
	}
	if _, err := EnsureBlock(path, block); err == nil {
		t.Fatal("EnsureBlock must refuse what CheckAppendable refuses")
	}
	content, _ := os.ReadFile(path)
	if strings.Contains(string(content), blockBegin) {
		t.Fatal("refused hook was still modified")
	}
}

func TestHookBlockRefusesSymlinksAndDirectories(t *testing.T) {
	dir := t.TempDir()
	block := HookBlock("post-commit", "/usr/bin/everref")

	target := filepath.Join(dir, "real-hook")
	if err := os.WriteFile(target, []byte("#!/bin/sh\necho shared\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "post-commit")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	var ua *UnappendableError
	if err := CheckAppendable(link, block); !asUnappendable(err, &ua) {
		t.Fatalf("symlinked hook must be refused with the block: %v", err)
	}
	if _, err := EnsureBlock(link, block); err == nil {
		t.Fatal("EnsureBlock rewrote a symlinked hook")
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced")
	}
	if changed, err := RemoveBlock(link); err != nil || changed {
		t.Fatalf("RemoveBlock must leave symlinks alone: changed=%v err=%v", changed, err)
	}

	dirHook := filepath.Join(dir, "pre-push")
	if err := os.Mkdir(dirHook, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CheckAppendable(dirHook, block); !asUnappendable(err, &ua) {
		t.Fatalf("directory hook must be refused with the block: %v", err)
	}
}

func TestControlSafe(t *testing.T) {
	if err := controlSafe("path", "/ordinary/path with spaces"); err != nil {
		t.Fatalf("plain path rejected: %v", err)
	}
	for _, bad := range []string{"/p\nath", "/p\rath", "expr\x00", "a\x7fb"} {
		if controlSafe("x", bad) == nil {
			t.Errorf("control character accepted in %q", bad)
		}
	}
}

func asUnappendable(err error, target **UnappendableError) bool {
	ua, ok := err.(*UnappendableError)
	if ok {
		*target = ua
	}
	return ok
}

func TestUnitRendering(t *testing.T) {
	units := DesiredUnits("/home/u/proj", "/home/u/proj/.git", "/usr/bin/everref", []string{"hourly", "*:0/15"})
	if len(units) != 4 {
		t.Fatalf("unit count = %d, want 4 (two pairs)", len(units))
	}
	id := RepoID("/home/u/proj/.git")
	timer := units[UnitBase(id, "hourly")+".timer"]
	if !strings.Contains(timer, "OnCalendar=hourly") || !strings.Contains(timer, "Persistent=true") {
		t.Errorf("timer content:\n%s", timer)
	}
	service := units[UnitBase(id, "hourly")+".service"]
	for _, want := range []string{`ExecStart="/usr/bin/everref" -C "/home/u/proj" run --schedule "hourly"`, "Type=oneshot"} {
		if !strings.Contains(service, want) {
			t.Errorf("service missing %q:\n%s", want, service)
		}
	}
	// Names are stable and per-repository.
	if RepoID("/home/u/proj/.git") != id {
		t.Error("RepoID not stable")
	}
	if RepoID("/elsewhere/.git") == id {
		t.Error("RepoID not distinguishing repositories")
	}
	if UnitBase(id, "hourly") == UnitBase(id, "daily") {
		t.Error("cadences must map to distinct units")
	}
}

func TestSystemdQuote(t *testing.T) {
	if got := systemdQuote(`/pa th/"x"\y`); got != `"/pa th/\"x\"\\y"` {
		t.Fatalf("quote = %s", got)
	}
}

// TestBlockConvergence pins the reconciler invariant of design §8.3/§11:
// from any starting state, EnsureBlock converges to the same content, and
// a second application is a no-op.
func TestBlockConvergence(t *testing.T) {
	block := HookBlock("post-commit", "/usr/bin/everref")
	starts := map[string]*string{
		"absent":         nil,
		"empty shell":    strPtr("#!/bin/sh\n"),
		"custom shell":   strPtr("#!/bin/sh\necho custom\n"),
		"stale block":    strPtr("#!/bin/sh\n\n" + HookBlock("post-commit", "/old/everref")),
		"block+custom":   strPtr("#!/bin/sh\necho custom\n\n" + HookBlock("post-commit", "/old/everref")),
		"no trailing nl": strPtr("#!/bin/sh\necho x"),
	}
	for name, start := range starts {
		dir := t.TempDir()
		path := filepath.Join(dir, "post-commit")
		if start != nil {
			if err := os.WriteFile(path, []byte(*start), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := EnsureBlock(path, block); err != nil {
			t.Fatalf("%s: first apply: %v", name, err)
		}
		first, _ := os.ReadFile(path)
		changed, err := EnsureBlock(path, block)
		if err != nil || changed {
			t.Fatalf("%s: second apply not a no-op: changed=%v err=%v", name, changed, err)
		}
		second, _ := os.ReadFile(path)
		if string(first) != string(second) {
			t.Fatalf("%s: content did not converge", name)
		}
		if !strings.Contains(string(first), block) {
			t.Fatalf("%s: block absent after convergence", name)
		}
	}
}

func strPtr(s string) *string { return &s }

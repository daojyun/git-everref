package gitx

import (
	"errors"
	"strings"
	"testing"
)

// fakeRunner answers invocations whose argument string ends with a
// registered key, so tests need not spell out the -c prefix run() adds.
type fakeRunner struct {
	responses map[string]fakeResp
	calls     []string
}

type fakeResp struct {
	out  string
	errs string
	code int
}

func (f *fakeRunner) Run(dir string, env []string, stdin string, args ...string) (string, string, int, error) {
	joined := strings.Join(args, " ")
	f.calls = append(f.calls, joined)
	for key, r := range f.responses {
		if strings.HasSuffix(joined, key) {
			return r.out, r.errs, r.code, nil
		}
	}
	return "", "unexpected git invocation: " + joined, 128, nil
}

func fakeGit(responses map[string]fakeResp) (*Git, *fakeRunner) {
	r := &fakeRunner{responses: responses}
	return &Git{Runner: r}, r
}

func TestPushRejectionParsing(t *testing.T) {
	raceOut := "To /backup.git\n!\trefs/x:refs/x\t[rejected] (fetch first)\nDone\n"
	g, _ := fakeGit(map[string]fakeResp{
		"push --porcelain -- backup abc:refs/x": {out: raceOut, code: 1},
	})
	err := g.Push("backup", "abc", "refs/x")
	var rej *PushRejectedError
	if !errors.As(err, &rej) {
		t.Fatalf("want PushRejectedError, got %v", err)
	}
	if !rej.Retryable() {
		t.Errorf("a fetch-first rejection is a lost race and must be retryable: %q", rej.Reason)
	}

	raceOut2 := "To /backup.git\n!\trefs/x:refs/x\t[remote rejected] (incorrect old value provided)\nDone\n"
	g, _ = fakeGit(map[string]fakeResp{
		"push --porcelain -- backup abc:refs/x": {out: raceOut2, code: 1},
	})
	err = g.Push("backup", "abc", "refs/x")
	if !errors.As(err, &rej) || !rej.Retryable() {
		t.Errorf("a mid-transaction ref move is a lost race and must be retryable: %v", err)
	}

	hookOut := "To /backup.git\n!\trefs/x:refs/x\t[remote rejected] (hook declined)\nDone\n"
	g, _ = fakeGit(map[string]fakeResp{
		"push --porcelain -- backup abc:refs/x": {out: hookOut, code: 1},
	})
	err = g.Push("backup", "abc", "refs/x")
	if !errors.As(err, &rej) {
		t.Fatalf("want PushRejectedError, got %v", err)
	}
	if rej.Retryable() {
		t.Errorf("a hook decline is permanent and must not be retried: %q", rej.Reason)
	}

	// A non-rejection failure surfaces as a plain command error.
	g, _ = fakeGit(map[string]fakeResp{
		"push --porcelain -- backup abc:refs/x": {errs: "fatal: unable to connect", code: 128},
	})
	err = g.Push("backup", "abc", "refs/x")
	if errors.As(err, &rej) {
		t.Errorf("connection failure misclassified as rejection")
	}
	var ce *CmdError
	if !errors.As(err, &ce) {
		t.Errorf("want CmdError, got %v", err)
	}
}

func TestLsRemoteParsing(t *testing.T) {
	out := "aaa\trefs/heads/main\n" +
		"bbb\trefs/tags/v1\n" +
		"ccc\trefs/tags/v1^{}\n" // peeled line must be skipped
	g, _ := fakeGit(map[string]fakeResp{"ls-remote -- backup": {out: out}})
	refs, err := g.LsRemote("backup")
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs["refs/heads/main"] != "aaa" || refs["refs/tags/v1"] != "bbb" {
		t.Fatalf("parsed refs = %v", refs)
	}
}

func TestRevParseMissingRef(t *testing.T) {
	g, _ := fakeGit(map[string]fakeResp{
		"rev-parse --verify --quiet refs/heads/nope": {code: 1},
	})
	_, ok, err := g.RevParse("refs/heads/nope")
	if err != nil || ok {
		t.Fatalf("missing ref: ok=%v err=%v", ok, err)
	}
}

func TestCurrentBranch(t *testing.T) {
	// A branch named like a ref namespace must resolve to itself, so the
	// full symbolic ref is used, never the disambiguated --short form.
	g, _ := fakeGit(map[string]fakeResp{
		"symbolic-ref --quiet HEAD": {out: "refs/heads/remotes/origin/main\n"},
	})
	name, ok, err := g.CurrentBranch()
	if err != nil || !ok || name != "remotes/origin/main" {
		t.Fatalf("got %q ok=%v err=%v", name, ok, err)
	}

	g, _ = fakeGit(map[string]fakeResp{"symbolic-ref --quiet HEAD": {code: 1}})
	if _, ok, _ := g.CurrentBranch(); ok {
		t.Error("detached HEAD reported a branch")
	}

	g, _ = fakeGit(map[string]fakeResp{"symbolic-ref --quiet HEAD": {out: "refs/notes/x\n"}})
	if _, ok, _ := g.CurrentBranch(); ok {
		t.Error("HEAD outside refs/heads reported a branch")
	}
}

func TestConfigGetRegexpNoMatches(t *testing.T) {
	g, _ := fakeGit(map[string]fakeResp{"config --get-regexp ^everref\\.": {code: 1}})
	kvs, err := g.ConfigGetRegexp(`^everref\.`)
	if err != nil || kvs != nil {
		t.Fatalf("no matches: kvs=%v err=%v", kvs, err)
	}
}

func TestInternalInvocationsNeutraliseHooks(t *testing.T) {
	g, r := fakeGit(map[string]fakeResp{"remote": {out: "origin\n"}})
	if _, err := g.Remotes(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.calls[0], "core.hooksPath=/dev/null") {
		t.Errorf("hooks not neutralised: %q", r.calls[0])
	}
}

// Package gitx is everref's thin command layer over the system git binary.
// Everything everref does to a repository goes through here, so every action
// is a plain git command that can be printed and audited, and tests can swap
// the Runner for a fake.
package gitx

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Runner executes one git invocation. dir is the working directory ("" for
// the process cwd); extraEnv is appended to the inherited environment.
type Runner interface {
	Run(dir string, extraEnv []string, stdin string, args ...string) (stdout, stderr string, exitCode int, err error)
}

type execRunner struct{}

func (execRunner) Run(dir string, extraEnv []string, stdin string, args ...string) (string, string, int, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
			err = nil // a nonzero exit is reported through code, not err
		}
	}
	return out.String(), errb.String(), code, err
}

// CmdError reports a git command that exited nonzero.
type CmdError struct {
	Args   []string
	Stderr string
	Code   int
}

func (e *CmdError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = fmt.Sprintf("exit status %d", e.Code)
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.Args, " "), msg)
}

// PushRejectedError is a push the receiving side refused.
type PushRejectedError struct {
	Dst    string
	Reason string
}

func (e *PushRejectedError) Error() string {
	return fmt.Sprintf("push to %s rejected: %s", e.Dst, e.Reason)
}

// Retryable reports whether the rejection looks like a lost race with a
// concurrent writer — stale local view of the remote — where re-reading the
// remote and deciding again can succeed. A policy refusal such as a remote
// hook decline is permanent and must not be retried.
func (e *PushRejectedError) Retryable() bool {
	// "incorrect old value provided" is receive-pack's wording when a ref
	// moved between advertisement and update — a lost race by definition.
	for _, s := range []string{"non-fast-forward", "fetch first", "already exists", "stale info", "cannot lock ref", "incorrect old value"} {
		if strings.Contains(e.Reason, s) {
			return true
		}
	}
	return false
}

// Git runs commands against one repository.
type Git struct {
	Dir       string   // repository to operate in ("" = cwd)
	Overrides []string // user-supplied -c key=value pairs, applied to every call
	Runner    Runner
	Trace     func(args []string) // called before each invocation when verbose
}

// New returns a Git bound to dir using the real system git.
func New(dir string, overrides []string) *Git {
	return &Git{Dir: dir, Overrides: overrides, Runner: execRunner{}}
}

func (g *Git) run(stdin string, extraEnv []string, args ...string) (string, error) {
	return g.runOpt(true, stdin, extraEnv, args...)
}

func (g *Git) runOpt(neutraliseHooks bool, stdin string, extraEnv []string, args ...string) (string, error) {
	full := make([]string, 0, len(args)+2*len(g.Overrides)+2)
	for _, o := range g.Overrides {
		full = append(full, "-c", o)
	}
	// Internal invocations must never fire the user's hooks: everref's own
	// pushes would otherwise re-trigger pre-push (design §8.1).
	if neutraliseHooks {
		full = append(full, "-c", "core.hooksPath=/dev/null")
	}
	full = append(full, args...)
	env := append([]string{"EVERREF_INTERNAL=1"}, extraEnv...)
	if g.Trace != nil {
		g.Trace(full)
	}
	stdout, stderr, code, err := g.Runner.Run(g.Dir, env, stdin, full...)
	if err != nil {
		return "", fmt.Errorf("running git %s: %w", strings.Join(args, " "), err)
	}
	if code != 0 {
		return stdout, &CmdError{Args: args, Stderr: stderr, Code: code}
	}
	return stdout, nil
}

func exitCode(err error) (int, bool) {
	var ce *CmdError
	if errors.As(err, &ce) {
		return ce.Code, true
	}
	return 0, false
}

// RevParse resolves a ref to an object id; ok is false when the ref does not
// exist.
func (g *Git) RevParse(ref string) (oid string, ok bool, err error) {
	out, err := g.run("", nil, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		if code, is := exitCode(err); is && code == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimSpace(out), true, nil
}

// CurrentBranch returns the checked-out branch name; ok is false on a
// detached HEAD. The name is taken from the full symbolic ref, never the
// disambiguated --short form, so a branch named like a ref namespace
// (e.g. remotes/origin/main) resolves to itself.
func (g *Git) CurrentBranch() (name string, ok bool, err error) {
	out, err := g.run("", nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		if code, is := exitCode(err); is && code == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	name, isBranch := strings.CutPrefix(strings.TrimSpace(out), "refs/heads/")
	if !isBranch {
		return "", false, nil // HEAD points outside refs/heads: not a branch
	}
	return name, true, nil
}

// LsRemote lists a remote's refs matching the patterns, as ref name → oid.
// Peeled tag lines (ref^{}) are skipped.
func (g *Git) LsRemote(remote string, patterns ...string) (map[string]string, error) {
	args := append([]string{"ls-remote", "--", remote}, patterns...)
	out, err := g.run("", nil, args...)
	if err != nil {
		return nil, err
	}
	refs := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		oid, ref, found := strings.Cut(strings.TrimSpace(line), "\t")
		if !found || strings.HasSuffix(ref, "^{}") {
			continue
		}
		refs[ref] = oid
	}
	return refs, nil
}

// Fetch fetches from a remote with explicit refspecs only: no tag following
// and no opportunistic tracking-ref updates. FETCH_HEAD is still written, as
// on any fetch.
func (g *Git) Fetch(remote string, refspecs ...string) error {
	args := append([]string{"fetch", "--quiet", "--no-tags", "--", remote}, refspecs...)
	_, err := g.run("", nil, args...)
	return err
}

// Push pushes one src (ref or oid) to one fully qualified dst ref. A refusal
// by the receiving side is reported as *PushRejectedError.
func (g *Git) Push(remote, src, dst string) error {
	out, err := g.run("", nil, "push", "--porcelain", "--", remote, src+":"+dst)
	if err == nil {
		return nil
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "!") {
			reason := line
			if i := strings.Index(line, "["); i >= 0 {
				reason = strings.TrimSpace(line[i:])
			}
			return &PushRejectedError{Dst: dst, Reason: reason}
		}
	}
	return err
}

// IsAncestor reports whether a is an ancestor of b (a == b counts).
func (g *Git) IsAncestor(a, b string) (bool, error) {
	_, err := g.run("", nil, "merge-base", "--is-ancestor", a, b)
	if err != nil {
		if code, is := exitCode(err); is && code == 1 {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// HasObject reports whether an object exists locally.
func (g *Git) HasObject(oid string) bool {
	_, err := g.run("", nil, "cat-file", "-e", oid)
	return err == nil
}

// CommitMessage returns the full message of a commit already present locally.
func (g *Git) CommitMessage(oid string) (string, error) {
	return g.run("", nil, "show", "--no-patch", "--format=%B", oid)
}

// CommitLog dumps the commit chain from oid, newest first, in the format
// journal.ParseDump expects.
func (g *Git) CommitLog(oid string) (string, error) {
	return g.run("", nil, "log", "--format=%ct%x00%B%x1e", oid)
}

// CreateRef atomically creates a local ref that must not already exist —
// the never-overwrite guarantee of restore rests on this (design §6).
func (g *Git) CreateRef(ref, oid string) error {
	_, err := g.run("create "+ref+" "+oid+"\n", nil, "update-ref", "--stdin")
	return err
}

// RevListCount returns the number of commits reachable from oid.
func (g *Git) RevListCount(oid string) (int, error) {
	out, err := g.run("", nil, "rev-list", "--count", oid)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// RevListBefore returns the newest commit reachable from tip whose committer
// date is at or before cutoff; ok is false when no commit is that old.
func (g *Git) RevListBefore(tip string, cutoff int64) (oid string, ok bool, err error) {
	before := time.Unix(cutoff, 0).UTC().Format("2006-01-02T15:04:05Z")
	out, err := g.run("", nil, "rev-list", "-1", "--before="+before, tip)
	if err != nil {
		return "", false, err
	}
	oid = strings.TrimSpace(out)
	return oid, oid != "", nil
}

// EmptyTree writes (if needed) and returns the empty tree's oid, valid for
// the repository's hash algorithm.
func (g *Git) EmptyTree() (string, error) {
	out, err := g.run("", nil, "mktree")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// CommitTree creates a commit with a fixed everref identity and the given
// observation time, so journal entries are deterministic and never depend on
// the user's git identity being configured.
func (g *Git) CommitTree(tree string, parents []string, message string, when time.Time) (string, error) {
	date := fmt.Sprintf("%d +0000", when.Unix())
	env := []string{
		"GIT_AUTHOR_NAME=everref", "GIT_AUTHOR_EMAIL=everref@invalid",
		"GIT_COMMITTER_NAME=everref", "GIT_COMMITTER_EMAIL=everref@invalid",
		"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date,
	}
	args := []string{"commit-tree", tree, "-m", message}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	out, err := g.run("", env, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Version returns git's major and minor version numbers, parsed from
// `git version` output such as "git version 2.28.0" or
// "git version 2.39.2 (Apple Git-145)".
func (g *Git) Version() (major, minor int, err error) {
	out, err := g.run("", nil, "version")
	if err != nil {
		return 0, 0, err
	}
	for _, f := range strings.Fields(out) {
		if f == "" || f[0] < '0' || f[0] > '9' {
			continue
		}
		parts := strings.SplitN(f, ".", 3)
		if len(parts) < 2 {
			break
		}
		major, majErr := strconv.Atoi(parts[0])
		minor, minErr := strconv.Atoi(parts[1])
		if majErr != nil || minErr != nil {
			break
		}
		return major, minor, nil
	}
	return 0, 0, fmt.Errorf("cannot parse a version from %q", strings.TrimSpace(out))
}

// CheckRefFormat validates a fully qualified ref name.
func (g *Git) CheckRefFormat(ref string) error {
	_, err := g.run("", nil, "check-ref-format", ref)
	if err != nil {
		return fmt.Errorf("%q is not a valid ref name", ref)
	}
	return nil
}

// ForEachRef lists local refs matching the patterns, as ref name → oid.
func (g *Git) ForEachRef(patterns ...string) (map[string]string, error) {
	args := append([]string{"for-each-ref", "--format=%(objectname) %(refname)"}, patterns...)
	out, err := g.run("", nil, args...)
	if err != nil {
		return nil, err
	}
	refs := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		oid, ref, found := strings.Cut(strings.TrimSpace(line), " ")
		if found {
			refs[ref] = oid
		}
	}
	return refs, nil
}

// DeleteRef removes one local ref.
func (g *Git) DeleteRef(ref string) error {
	_, err := g.run("", nil, "update-ref", "-d", ref)
	return err
}

// DeleteRefGuarded removes one local ref atomically, only if it still
// points at old — git refuses the deletion when the ref moved after the
// caller verified it.
func (g *Git) DeleteRefGuarded(ref, old string) error {
	_, err := g.run("", nil, "update-ref", "-d", ref, old)
	return err
}

// WorktreeBranches returns the fully qualified refs checked out in any
// worktree of the repository (detached worktrees contribute nothing).
func (g *Git) WorktreeBranches() (map[string]bool, error) {
	out, err := g.run("", nil, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	branches := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(line), "branch "); ok {
			branches[ref] = true
		}
	}
	return branches, nil
}

// Remotes lists the repository's configured remote names.
func (g *Git) Remotes() ([]string, error) {
	out, err := g.run("", nil, "remote")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			names = append(names, l)
		}
	}
	return names, nil
}

// GitCommonDir returns the repository's common .git directory — shared by
// all linked worktrees — so per-repository state such as the run lock is
// truly per repository, not per worktree.
func (g *Git) GitCommonDir() (string, error) {
	out, err := g.run("", nil, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(out)
	if !filepath.IsAbs(p) {
		base := g.Dir
		if base == "" {
			if base, err = os.Getwd(); err != nil {
				return "", err
			}
		}
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p), nil
}

// ConfigGet returns a single config value; ok is false when unset.
func (g *Git) ConfigGet(key string) (string, bool, error) {
	out, err := g.run("", nil, "config", "--get", key)
	if err != nil {
		if code, is := exitCode(err); is && code == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimSpace(out), true, nil
}

// HooksPathConfig returns the user's core.hooksPath. It must bypass the
// hook-neutralising -c override every internal invocation carries, or the
// override itself would be read back as the answer.
func (g *Git) HooksPathConfig() (string, bool, error) {
	out, err := g.runOpt(false, "", nil, "config", "--get", "core.hooksPath")
	if err != nil {
		if code, is := exitCode(err); is && code == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimSpace(out), true, nil
}

// Toplevel returns the working tree's top-level directory.
func (g *Git) Toplevel() (string, error) {
	out, err := g.run("", nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ConfigGetRegexp returns key/value pairs for config keys matching the
// pattern; no matches is not an error.
func (g *Git) ConfigGetRegexp(pattern string) ([][2]string, error) {
	out, err := g.run("", nil, "config", "--get-regexp", pattern)
	if err != nil {
		if code, is := exitCode(err); is && code == 1 {
			return nil, nil
		}
		return nil, err
	}
	var kvs [][2]string
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		k, v, _ := strings.Cut(line, " ")
		kvs = append(kvs, [2]string{k, v})
	}
	return kvs, nil
}

// ConfigAdd appends a value to a multi-valued key in the repository config.
func (g *Git) ConfigAdd(key, value string) error {
	_, err := g.run("", nil, "config", "--local", "--add", key, value)
	return err
}

// ConfigSet sets a single-valued key, replacing any existing values.
func (g *Git) ConfigSet(key, value string) error {
	_, err := g.run("", nil, "config", "--local", "--replace-all", key, value)
	return err
}

// ConfigUnsetKey removes every value of key; a missing key is not an error.
func (g *Git) ConfigUnsetKey(key string) error {
	_, err := g.run("", nil, "config", "--local", "--unset-all", key)
	if err != nil {
		if code, is := exitCode(err); is && code == 5 {
			return nil
		}
	}
	return err
}

// ConfigUnsetValue removes the values of key equal to value; missing values
// are not an error.
func (g *Git) ConfigUnsetValue(key, value string) error {
	pattern := "^" + regexpQuote(value) + "$"
	_, err := g.run("", nil, "config", "--local", "--unset-all", key, pattern)
	if err != nil {
		if code, is := exitCode(err); is && code == 5 {
			return nil
		}
	}
	return err
}

// ConfigRemoveSection deletes a whole config section; a missing section is
// not an error.
func (g *Git) ConfigRemoveSection(section string) error {
	_, err := g.run("", nil, "config", "--local", "--remove-section", section)
	if err != nil {
		if code, is := exitCode(err); is && code == 128 {
			return nil
		}
	}
	return err
}

func regexpQuote(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\.+*?()|[]{}^$`, r) {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

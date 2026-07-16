package reconcile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/daojyun/git-everref/internal/gitx"
)

const (
	blockBegin = "# >>> everref managed block — do not edit between these markers"
	blockEnd   = "# <<< everref managed block"
)

// hookEvents are the only hooks everref ever manages (design §8.1).
var hookEvents = []string{"post-commit", "pre-push", "reference-transaction"}

// HooksDir resolves the directory git actually consults: core.hooksPath
// first (a relative value resolves against the working tree top level, as
// git resolves it), else the common .git/hooks — so hook managers such as
// husky are coexisted with, not fought (design §8.3).
func HooksDir(g *gitx.Git) (string, error) {
	if v, ok, err := g.HooksPathConfig(); err != nil {
		return "", err
	} else if ok && v != "" {
		if filepath.IsAbs(v) {
			return filepath.Clean(v), nil
		}
		top, err := g.Toplevel()
		if err != nil {
			return "", err
		}
		return filepath.Join(top, v), nil
	}
	common, err := g.GitCommonDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(common, "hooks"), nil
}

// shellQuote renders s as a single-quoted POSIX shell word — the one
// quoting form that neutralises every metacharacter ($, ", backticks,
// backslashes). An embedded single quote is escaped the standard way,
// close–backslash–reopen:
//
//	'\''
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// HookBlock renders the managed block for one hook event. The content is
// fixed apart from the everref binary path, which is embedded as a
// single-quoted shell word — nothing from config values is embedded, so a
// committed policy cannot inject commands (design §8).
func HookBlock(event, exe string) string {
	// Every expansion of a possibly-unset variable carries a :- default:
	// the block may be appended into a user hook that enables `set -u`,
	// where a bare $EVERREF_INTERNAL would abort the hook — and for
	// reference-transaction's prepared state, the user's transaction.
	var body string
	switch event {
	case "post-commit":
		body = fmt.Sprintf(`if [ -z "${EVERREF_INTERNAL:-}" ]; then
  %s run --trigger post-commit --detach || true
fi`, shellQuote(exe))
	case "pre-push":
		// Consumes the pushed-refs list from stdin; if an earlier part of
		// the hook already drained it, everref falls back to every branch
		// marked with the pre-push trigger.
		body = fmt.Sprintf(`if [ -z "${EVERREF_INTERNAL:-}" ]; then
  everref_refs=""
  while read everref_l everref_lo everref_r everref_ro; do
    case "$everref_l" in
      refs/heads/*) everref_refs="$everref_refs ${everref_l#refs/heads/}" ;;
    esac
  done
  # $everref_refs is unquoted on purpose: it is a space-joined list of
  # branch names, git's ref syntax forbids shell glob characters, and the
  # words land in argv — everref never re-evaluates them.
  %s run --trigger pre-push --detach $everref_refs || true
fi`, shellQuote(exe))
	case "reference-transaction":
		// Git (≥ 2.28) runs this hook for every ref update in the
		// repository, so the filter is pure shell builtins and a process
		// is spawned only when a committed transaction touched a
		// remote-tracking ref. Stdin is drained in every state — the
		// prepared and aborted invocations must not leave git writing
		// into a closed pipe. Recursion cannot happen: everref's own
		// fetches run with core.hooksPath neutralised and
		// EVERREF_INTERNAL set (design §8.1).
		body = fmt.Sprintf(`if [ -z "${EVERREF_INTERNAL:-}" ]; then
  everref_refs=""
  while read everref_old everref_new everref_ref; do
    case "$everref_ref" in
      refs/remotes/*) everref_refs="$everref_refs ${everref_ref#refs/remotes/}" ;;
    esac
  done
  # $everref_refs is unquoted for the same reason as in pre-push.
  if [ "${1:-}" = "committed" ] && [ -n "$everref_refs" ]; then
    %s run --trigger reference-transaction --detach $everref_refs || true
  fi
fi`, shellQuote(exe))
	}
	return blockBegin + "\n" + body + "\n" + blockEnd + "\n"
}

// UnappendableError reports a hook file everref cannot extend safely; the
// caller prints Block for manual merging and the add fails as a whole
// (design §8.1).
type UnappendableError struct {
	Path   string
	Reason string
	Block  string
}

func (e *UnappendableError) Error() string {
	reason := e.Reason
	if reason == "" {
		reason = "it is not a shell script"
	}
	return fmt.Sprintf("hook %s cannot be extended safely (%s); merge this block into your hook by hand, then retry:\n\n%s", e.Path, reason, e.Block)
}

// inspectHook reads a hook file, refusing shapes everref must not rewrite:
// a directory, or a symlink (rewriting would either de-link it or edit a
// target possibly shared with other repositories). exists is false when the
// path is absent.
func inspectHook(path, block string) (content string, exists bool, err error) {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", true, &UnappendableError{Path: path, Reason: "it is a symlink, and everref will rewrite neither the link nor its possibly shared target", Block: block}
	}
	if fi.IsDir() {
		return "", true, &UnappendableError{Path: path, Reason: "it is a directory", Block: block}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", true, err
	}
	return string(data), true, nil
}

// CheckAppendable verifies EnsureBlock would succeed for the hook file,
// without modifying anything — add calls this before writing any config.
func CheckAppendable(path, block string) error {
	content, exists, err := inspectHook(path, block)
	if err != nil || !exists {
		return err
	}
	if _, _, found := cutBlock(content); found {
		return nil
	}
	if !shellish(content) {
		return &UnappendableError{Path: path, Block: block}
	}
	return nil
}

// EnsureBlock installs or refreshes the managed block in the hook file,
// creating the file when absent and appending to an existing shell hook.
// Returns whether anything changed.
func EnsureBlock(path, block string) (bool, error) {
	s, exists, err := inspectHook(path, block)
	if err != nil {
		return false, err
	}
	if !exists {
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			return false, err
		}
		return true, writeExecutable(path, "#!/bin/sh\n\n"+block)
	}
	if before, after, found := cutBlock(s); found {
		current := s[len(before) : len(s)-len(after)]
		if current == block {
			return false, nil
		}
		return true, writeExecutable(path, before+block+after)
	}
	if !shellish(s) {
		return false, &UnappendableError{Path: path, Block: block}
	}
	if !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return true, writeExecutable(path, s+"\n"+block)
}

// RemoveBlock strips the managed block; a file that then holds nothing but
// its shebang is deleted entirely. Unmarked content is never touched, and
// symlinked or directory hooks are left alone — everref never wrote into
// them.
func RemoveBlock(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
		return false, nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	before, after, found := cutBlock(string(content))
	if !found {
		return false, nil
	}
	rest := strings.TrimRight(before, "\n") + after
	if t := strings.TrimSpace(rest); t == "" || t == "#!/bin/sh" {
		return true, os.Remove(path)
	}
	if !strings.HasSuffix(rest, "\n") {
		rest += "\n"
	}
	return true, writeExecutable(path, rest)
}

// cutBlock splits content around the managed block (markers inclusive).
func cutBlock(content string) (before, after string, found bool) {
	i := strings.Index(content, blockBegin)
	if i < 0 {
		return "", "", false
	}
	j := strings.Index(content[i:], blockEnd)
	if j < 0 {
		return "", "", false
	}
	end := i + j + len(blockEnd)
	if end < len(content) && content[end] == '\n' {
		end++
	}
	return content[:i], content[end:], true
}

// shellish reports whether an existing hook looks like a shell script we
// can append to.
func shellish(content string) bool {
	first, _, _ := strings.Cut(content, "\n")
	return strings.HasPrefix(first, "#!") && strings.Contains(first, "sh")
}

func writeExecutable(path, content string) error {
	tmp := path + ".everref.tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o755); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// syncHooks makes the hook files match the desired event set.
func syncHooks(g *gitx.Git, events []string, opt Options) error {
	dir, err := HooksDir(g)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, e := range events {
		want[e] = true
	}
	for _, event := range hookEvents {
		path := filepath.Join(dir, event)
		if want[event] {
			block := HookBlock(event, opt.Exe)
			if opt.DryRun {
				if err := CheckAppendable(path, block); err != nil {
					return err
				}
				content, err := os.ReadFile(path)
				if err != nil || !strings.Contains(string(content), block) {
					opt.report("would install the everref block in %s", path)
				}
				continue
			}
			changed, err := EnsureBlock(path, block)
			if err != nil {
				return err
			}
			if changed {
				opt.report("installed the everref block in %s", path)
			}
		} else {
			if opt.DryRun {
				if content, err := os.ReadFile(path); err == nil && strings.Contains(string(content), blockBegin) {
					opt.report("would remove the everref block from %s", path)
				}
				continue
			}
			changed, err := RemoveBlock(path)
			if err != nil {
				return err
			}
			if changed {
				opt.report("removed the everref block from %s", path)
			}
		}
	}
	return nil
}

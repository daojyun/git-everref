package cli

import (
	"os"
	"os/exec"
	"path/filepath"
)

// invokedExe returns the path the trigger artifacts (hook blocks, systemd
// units) should invoke for this binary. It prefers the path the process
// was started through over the fully resolved os.Executable(): package
// managers that install behind a symlink (Nix profiles, Homebrew) keep
// the symlink stable across upgrades while its target changes, so the
// resolved target is doomed on the next upgrade, and every managed repo
// would invoke a dead path until reconciliation happened to run there.
// The invoked path is accepted only when it demonstrably names this very
// binary; anything else falls back to the resolved path, and failing
// that to a bare "everref" left to PATH.
func invokedExe() string {
	resolved, rerr := os.Executable()
	if arg0 := os.Args[0]; arg0 != "" {
		if found, err := exec.LookPath(arg0); err == nil {
			if abs, err := filepath.Abs(found); err == nil {
				if rerr == nil && sameFile(abs, resolved) {
					return abs
				}
			}
		}
	}
	if rerr != nil || resolved == "" {
		// Last resort, left to PATH: the name the binary is installed
		// under everywhere ("everref" is an optional alias link).
		return "git-everref"
	}
	return resolved
}

// sameFile reports whether the two paths name the same file, following
// symlinks on both sides.
func sameFile(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}

package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// setArg0 swaps os.Args[0] for the test and restores it afterwards.
// os.Args is process-global: tests using this must stay serial.
func setArg0(t *testing.T, v string) {
	t.Helper()
	old := os.Args[0]
	os.Args[0] = v
	t.Cleanup(func() { os.Args[0] = old })
}

// The Nix/Homebrew case: invoked through a symlink to the real binary,
// the symlink path — stable across upgrades — is what gets embedded.
func TestInvokedExePrefersTheInvocationSymlink(t *testing.T) {
	real, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	link := filepath.Join(t.TempDir(), "git-everref")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}
	setArg0(t, link)
	if got := invokedExe(); got != link {
		t.Fatalf("invokedExe() = %q, want the invocation symlink %q", got, link)
	}
}

// An Args[0] naming some other executable must not be trusted: the
// resolved path wins.
func TestInvokedExeRejectsAForeignArg0(t *testing.T) {
	real, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	other := filepath.Join(t.TempDir(), "git-everref")
	if err := os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("writing decoy: %v", err)
	}
	setArg0(t, other)
	if got := invokedExe(); got != real {
		t.Fatalf("invokedExe() = %q, want the resolved binary %q", got, real)
	}
}

// A bare, unfindable Args[0] falls back to the resolved path.
func TestInvokedExeFallsBackWhenArg0IsUnusable(t *testing.T) {
	real, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	setArg0(t, "no-such-binary-on-any-path")
	if got := invokedExe(); got != real {
		t.Fatalf("invokedExe() = %q, want the resolved binary %q", got, real)
	}
}

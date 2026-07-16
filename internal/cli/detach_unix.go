//go:build unix

package cli

import "syscall"

// detachAttr detaches the child from the terminal and the parent's process
// group, so a hook-triggered run survives the git command that spawned it
// (design §8.1).
func detachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

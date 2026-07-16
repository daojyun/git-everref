//go:build !unix

package cli

import "syscall"

// detachAttr is a no-op on platforms without setsid; the child still runs
// with its output redirected to the log file.
func detachAttr() *syscall.SysProcAttr {
	return nil
}

// Command everref backs git branches and tags up to backup remotes as an
// append-only event log. Installed as git-everref it also runs as
// `git everref …`. See docs/design.md for the full design.
package main

import (
	"os"

	"github.com/daojyun/git-everref/internal/cli"
)

// version is stamped by the linker in release builds (see Makefile).
var version = "dev"

func main() {
	os.Exit(cli.Execute(version))
}

package reconcile

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/daojyun/git-everref/internal/gitx"
)

// RepoID is a short, stable hash of the repository's canonical common
// directory; it keys every unit belonging to this repository (design §8.3).
func RepoID(commonDir string) string {
	sum := sha256.Sum256([]byte(commonDir))
	return hex.EncodeToString(sum[:])[:12]
}

func schedID(expr string) string {
	sum := sha256.Sum256([]byte(expr))
	return hex.EncodeToString(sum[:])[:8]
}

// UnitBase names the unit pair for one repository cadence.
func UnitBase(repoID, expr string) string {
	return "everref-" + repoID + "-" + schedID(expr)
}

// UnitDir is the systemd user unit directory.
func UnitDir() string {
	if base := os.Getenv("XDG_CONFIG_HOME"); base != "" {
		return filepath.Join(base, "systemd", "user")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".config", "systemd", "user")
	}
	return filepath.Join(home, ".config", "systemd", "user")
}

// systemdQuote quotes one ExecStart argument the way systemd expects.
func systemdQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// controlSafe rejects text that could smuggle extra directives into a unit
// file — quoting cannot defuse a newline, so the render refuses outright
// (the design's "cannot inject" posture, §8).
func controlSafe(what, s string) error {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s %q contains a control character; refusing to render systemd units from it", what, s)
		}
	}
	return nil
}

// RenderTimer produces the .timer unit: Persistent=true so a firing missed
// while the machine slept runs at the next opportunity (design §8.2).
func RenderTimer(repoPath, expr string) string {
	return fmt.Sprintf(`[Unit]
Description=everref backup timer for %s

[Timer]
OnCalendar=%s
Persistent=true

[Install]
WantedBy=timers.target
`, repoPath, expr)
}

// RenderService produces the .service unit. The run backs up exactly the
// branches whose schedule matches the expression; a firing that finds its
// repository gone or its cadence dropped removes the unit that started it
// (design §8.3).
func RenderService(repoPath, expr, exe string) string {
	return fmt.Sprintf(`[Unit]
Description=everref scheduled backup of %s

[Service]
Type=oneshot
ExecStart=%s -C %s run --schedule %s
`, repoPath, systemdQuote(exe), systemdQuote(repoPath), systemdQuote(expr))
}

// DesiredUnits maps unit file name → content for a repository's schedules.
func DesiredUnits(repoPath, commonDir, exe string, schedules []string) map[string]string {
	units := map[string]string{}
	id := RepoID(commonDir)
	for _, expr := range schedules {
		base := UnitBase(id, expr)
		units[base+".timer"] = RenderTimer(repoPath, expr)
		units[base+".service"] = RenderService(repoPath, expr, exe)
	}
	return units
}

// systemctl runs one `systemctl --user` action; failures degrade to a
// report — a machine without a user manager still gets correct unit files,
// which take effect once one exists.
func systemctl(opt Options, args ...string) {
	if os.Getenv("EVERREF_NO_SYSTEMCTL") != "" {
		return
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return
	}
	cmd := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		opt.report("systemctl --user %s: %v (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
}

// syncUnits makes the unit directory match the desired schedule set for
// this repository. Units of other repositories (different RepoID) are never
// touched; units this repository generated under a previous path are found
// through the ledger and retired, which is what repairs a repository moved
// on disk at its next everref command (design §8.3).
func syncUnits(g *gitx.Git, schedules []string, opt Options) error {
	common, err := g.GitCommonDir()
	if err != nil {
		return err
	}
	top, err := g.Toplevel()
	if err != nil {
		// A bare repository can still be scheduled; fall back to the
		// common dir as the -C target.
		top = common
	}
	for what, s := range map[string]string{"repository path": top, "everref binary path": opt.Exe} {
		if err := controlSafe(what, s); err != nil {
			return err
		}
	}
	for _, expr := range schedules {
		if err := controlSafe("calendar expression", expr); err != nil {
			return err
		}
	}
	desired := DesiredUnits(top, common, opt.Exe, schedules)
	dir := UnitDir()

	existing := map[string]bool{}
	matches, _ := filepath.Glob(filepath.Join(dir, "everref-"+RepoID(common)+"-*"))
	for _, m := range matches {
		existing[filepath.Base(m)] = true
	}
	recordPath := filepath.Join(common, "everref", "units")
	for _, name := range readLedger(recordPath) {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			existing[name] = true
		}
	}

	var changedTimers []string
	changedUnits := false
	var names []string
	for name := range desired {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		content := desired[name]
		path := filepath.Join(dir, name)
		current, err := os.ReadFile(path)
		if err == nil && string(current) == content {
			continue
		}
		if opt.DryRun {
			opt.report("would write %s", path)
			continue
		}
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return err
		}
		tmp := path + ".everref.tmp"
		if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			return err
		}
		opt.report("wrote %s", path)
		changedUnits = true
		if strings.HasSuffix(name, ".timer") {
			changedTimers = append(changedTimers, name)
		}
	}

	var removedTimers []string
	var stale []string
	for name := range existing {
		if _, ok := desired[name]; !ok {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	for _, name := range stale {
		if opt.DryRun {
			opt.report("would remove %s", filepath.Join(dir, name))
			continue
		}
		if strings.HasSuffix(name, ".timer") {
			removedTimers = append(removedTimers, name)
		}
	}
	for _, name := range removedTimers {
		systemctl(opt, "disable", "--now", name)
	}
	if !opt.DryRun {
		for _, name := range stale {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
				return err
			}
			opt.report("removed %s", filepath.Join(dir, name))
		}
	}

	// A healed .service body (say, a new binary path) needs the reload as
	// much as a timer change: systemd keeps serving the in-memory
	// definition until told otherwise.
	if changedUnits || len(stale) > 0 {
		systemctl(opt, "daemon-reload")
	}
	for _, name := range changedTimers {
		systemctl(opt, "enable", "--now", name)
	}
	if !opt.DryRun {
		if err := writeLedger(recordPath, desired); err != nil {
			return err
		}
	}
	return nil
}

// readLedger returns the unit basenames this repository generated last time
// (empty when none). The ledger is a cache: losing it only means a moved
// repository's stale units wait for their own next firing to self-remove.
func readLedger(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var names []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "everref-") && !strings.Contains(line, "/") {
			names = append(names, line)
		}
	}
	return names
}

func writeLedger(path string, desired map[string]string) error {
	if len(desired) == 0 {
		err := os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var names []string
	for name := range desired {
		names = append(names, name)
	}
	sort.Strings(names)
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.Join(names, "\n")+"\n"), 0o666)
}

// RemoveUnitsForPath removes the unit pair for one repository path and
// cadence without needing the repository to exist — the self-removal path
// for a timer whose repository was deleted (design §8.3).
func RemoveUnitsForPath(repoPathGiven, commonDirGuess, expr string, opt Options) {
	dir := UnitDir()
	for _, guess := range []string{commonDirGuess, filepath.Join(repoPathGiven, ".git")} {
		base := UnitBase(RepoID(guess), expr)
		for _, suffix := range []string{".timer", ".service"} {
			path := filepath.Join(dir, base+suffix)
			if _, err := os.Stat(path); err != nil {
				continue
			}
			if strings.HasSuffix(suffix, ".timer") {
				systemctl(opt, "disable", "--now", base+suffix)
			}
			if err := os.Remove(path); err == nil {
				opt.report("removed orphaned %s", path)
			}
		}
	}
	systemctl(opt, "daemon-reload")
}

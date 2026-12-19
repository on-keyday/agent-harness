// Package hostspawn starts a command detached from the process that asks for
// it, so the command outlives that process and a restart of the unit it runs
// in: the runner's maintenance operations and the server's own
// (docs/superpowers/specs/2026-12-19-maintenance-operations-design.md §4.5).
// Every start goes through runner/hostcmd (CREATE_NO_WINDOW on Windows).
package hostspawn

import (
	"errors"
	"path/filepath"
	"strings"
)

// Spawn starts argv detached, its output appended to logPath ("" = none),
// under the transient unit name unit where the spawn uses one; wait returns
// the command's exit code.
type Spawn func(argv []string, logPath, unit string) (wait func() (int, error), err error)

// SystemdRunArgv runs argv as a transient user unit outside the caller's
// cgroup, so a restart of the unit the caller runs in does not end it;
// --wait makes systemd-run's exit status the command's. KillMode=process
// leaves what the command detaches running after it exits (the default kills
// the unit's whole cgroup: build_and_restart_all.py --stop-first and
// restart.py's detached restart would die with it), and --setenv=PATH gives
// it the caller's PATH, not the user manager's. --same-dir starts it in the
// caller's directory, as Session's child is, not the home directory; and the
// log path is made absolute, because systemd refuses a relative append: path
// and systemd-run then exits 1 having started nothing (a server whose
// --data-dir was relative ran no operation of its own).
func SystemdRunArgv(argv []string, logPath, unit string) []string {
	out := []string{"systemd-run", "--user", "--collect", "--quiet", "--wait", "--unit=" + unit,
		"--property=KillMode=process", "--setenv=PATH", "--same-dir"}
	if logPath != "" {
		if abs, err := filepath.Abs(logPath); err == nil {
			logPath = abs
		}
		out = append(out, "--property=StandardOutput=append:"+logPath, "--property=StandardError=append:"+logPath)
	}
	return append(append(out, "--"), argv...)
}

// UnitPart keeps s usable in a unit or file name.
func UnitPart(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
}

// ExitCode is a finished command's exit status.
func ExitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var ee interface{ ExitCode() int }
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return -1, err
}

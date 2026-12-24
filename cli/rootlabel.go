package cli

import (
	"strconv"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// RootLabel is a runner root as the runner listings show it: the path, marked
// "skills" when its tasks get the harness settings and skills injected and
// "no-worktree" when they run in the root itself -- "[skills]",
// "[no-worktree]", "[no-worktree+skills]", or no mark for a worktree root
// that does not inject (roots-file spec). Whether a task gets the skills is
// its root's setting, so it is said per root; the runner row carries no
// runner-wide +skills (operator, 2026-12-19). A nil mode (a runner that
// declared none) is unmarked: RunnerRootLabels gives such a runner's roots its
// runner-wide flag.
func RootLabel(path string, m *protocol.TaskWorkMode) string {
	if m == nil {
		return path
	}
	switch {
	case m.NoWorktree() && m.Inject():
		return path + " [no-worktree+skills]"
	case m.NoWorktree():
		return path + " [no-worktree]"
	case m.Inject():
		return path + " [skills]"
	}
	return path
}

// RunnerRootLabels are r's roots as RootLabel shows them, in its order.
func RunnerRootLabels(r protocol.RunnerInfo) []string {
	var modes []protocol.TaskWorkMode
	if m := r.RootModes(); r.RootModesPresent() && m != nil {
		modes = *m
	}
	out := make([]string, len(r.AllowedRoots))
	for i, ar := range r.AllowedRoots {
		var m *protocol.TaskWorkMode
		if i < len(modes) {
			m = &modes[i]
		}
		out[i] = RootLabel(string(ar.Path), m)
		// A runner from before per-root modes injects on every root or none
		// (its runner-wide skills_injected); its worktree mode is unknown.
		if m == nil && r.SkillsInjected() {
			out[i] += " [skills]"
		}
	}
	return out
}

// rootModeJSON is one root's mode in `ls --json` runner rows.
type rootModeJSON struct {
	Path     string `json:"path"`
	Worktree bool   `json:"worktree"`
	Inject   bool   `json:"inject"`
}

// rootModesJSON is r's root_modes, nil (omitted) when it declared none.
func rootModesJSON(r protocol.RunnerInfo) []rootModeJSON {
	m := r.RootModes()
	if !r.RootModesPresent() || m == nil {
		return nil
	}
	out := make([]rootModeJSON, 0, len(*m))
	for i, mode := range *m {
		if i >= len(r.AllowedRoots) {
			break
		}
		out = append(out, rootModeJSON{Path: string(r.AllowedRoots[i].Path), Worktree: !mode.NoWorktree(), Inject: mode.Inject()})
	}
	return out
}

// runnerRootsFileError is why r's last reread of its roots file failed, ""
// when it read well (roots-reload spec R4).
func runnerRootsFileError(r protocol.RunnerInfo) string {
	if e := r.RootsFileError(); r.RootsFileErrorPresent() && e != nil {
		return string(*e)
	}
	return ""
}

// RunnerAgentsFileError is runnerRootsFileError for its agents file.
func RunnerAgentsFileError(r protocol.RunnerInfo) string {
	if e := r.AgentsFileError(); r.AgentsFileErrorPresent() && e != nil {
		return string(*e)
	}
	return ""
}

// runnerFileErrorSuffix is the runner row's roots_file_error="…" and
// agents_file_error="…", each shown only when there is one.
func runnerFileErrorSuffix(r protocol.RunnerInfo) string {
	var s string
	if e := runnerRootsFileError(r); e != "" {
		s += "  roots_file_error=" + strconv.Quote(e)
	}
	if e := RunnerAgentsFileError(r); e != "" {
		s += "  agents_file_error=" + strconv.Quote(e)
	}
	return s
}

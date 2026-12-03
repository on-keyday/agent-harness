package cli

import (
	"strconv"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// RootLabel is a runner root as the runner listings show it: the path, marked
// when the root differs from the defaults (its own worktree per task, the
// harness settings and skills injected) — "[no-worktree]", "[no-skills]", or
// "[no-worktree+skills]" for a worktree-less root that injects (roots-file
// spec). A nil mode (a runner that declared none) is unmarked.
func RootLabel(path string, m *protocol.TaskWorkMode) string {
	if m == nil {
		return path
	}
	switch {
	case m.NoWorktree() && m.Inject():
		return path + " [no-worktree+skills]"
	case m.NoWorktree():
		return path + " [no-worktree]"
	case !m.Inject():
		return path + " [no-skills]"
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

// runnerRootsFileErrorSuffix is the runner row's roots_file_error="…", shown
// only when there is one.
func runnerRootsFileErrorSuffix(r protocol.RunnerInfo) string {
	if e := runnerRootsFileError(r); e != "" {
		return "  roots_file_error=" + strconv.Quote(e)
	}
	return ""
}

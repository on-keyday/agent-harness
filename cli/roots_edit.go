package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// Editing a runner's roots file from a client
// (docs/superpowers/specs/2026-12-24-runner-roots-remote-edit-design.md): the
// request, its answer, and what a runner row says about it, for every surface.

// RootsAdd, RootsSet, RootsRemove, MaxTasksEdit and DataRoutesEdit are the edits. A
// switch is "on", "off" or "" (not named: add takes the file's default, set
// keeps the value).
func RootsAdd(path, worktree, inject string) (protocol.RootsEdit, error) {
	return rootEdit(protocol.RootsEditOp_AddRoot, path, worktree, inject)
}

func RootsSet(path, worktree, inject string) (protocol.RootsEdit, error) {
	if worktree == "" && inject == "" {
		return protocol.RootsEdit{Op: protocol.RootsEditOp_SetRoot}, fmt.Errorf("nothing to change: name worktree, inject or both")
	}
	return rootEdit(protocol.RootsEditOp_SetRoot, path, worktree, inject)
}

func RootsRemove(path string) (protocol.RootsEdit, error) {
	return rootEdit(protocol.RootsEditOp_RemoveRoot, path, "", "")
}

func MaxTasksEdit(n uint64) (protocol.RootsEdit, error) {
	if n < 1 || n > protocol.MaxRunnerTasks {
		return protocol.RootsEdit{Op: protocol.RootsEditOp_SetMaxTasks}, fmt.Errorf("max tasks %d, want 1..%d", n, protocol.MaxRunnerTasks)
	}
	return protocol.RootsEdit{Op: protocol.RootsEditOp_SetMaxTasks, MaxTasks: uint16(n)}, nil
}

// DataRoutesEdit sets file_and_forward_routes: any, no-direct or no-splice.
func DataRoutesEdit(word string) (protocol.RootsEdit, error) {
	e := protocol.RootsEdit{Op: protocol.RootsEditOp_SetDataRoutes}
	p, err := protocol.ParseDataRoutePolicy(word)
	if err != nil {
		return e, err
	}
	e.SetDataRoutes(p)
	return e, nil
}

// DataRoutesMeaning says what a setting does, for every surface that offers it.
func DataRoutesMeaning(p protocol.DataRoutePolicy) string {
	switch p {
	case protocol.DataRoutesAny:
		return "splice, forwarded and direct are all taken; over direct, clients and the server learn this runner's addresses, local ones included"
	case protocol.DataRoutesNoDirect:
		return "direct is refused: no client's own connection is taken, and no client learns this runner's addresses from it"
	case protocol.DataRoutesNoSplice:
		return "splice is refused: the server cannot read them; a browser's file view and preview use splice and are refused too"
	}
	return "only forwarded is taken"
}

// RunnerDataRoutesStr is a row's file_and_forward_routes= value; "unsupported"
// is a build from before the setting.
func RunnerDataRoutesStr(r protocol.RunnerInfo) string {
	p, known := r.DataRoutes()
	if !known {
		return "unsupported"
	}
	return p.String()
}

// RunnerDataRoutesHelp is the row's setting in words, and what it does not
// cover.
func RunnerDataRoutesHelp(r protocol.RunnerInfo) string {
	p, known := r.DataRoutes()
	if !known {
		return "this runner's build is from before the setting: files take any route, port forwards only splice"
	}
	return DataRoutesMeaning(p) + ". " + protocol.DataRoutesOutOfScope
}

func rootEdit(op protocol.RootsEditOp, path, worktree, inject string) (protocol.RootsEdit, error) {
	e := protocol.RootsEdit{Op: op}
	if path == "" {
		return e, fmt.Errorf("no path given")
	}
	if len(path) > protocol.MaxRootsEditPathLen {
		return e, fmt.Errorf("the path is %d bytes, at most %d", len(path), protocol.MaxRootsEditPathLen)
	}
	e.SetPath([]byte(path))
	for _, s := range []struct {
		name, v string
		set     func(on bool)
	}{
		{"worktree", worktree, func(on bool) { e.SetWorktreePresent(true); e.SetWorktree(on) }},
		{"inject", inject, func(on bool) { e.SetInjectPresent(true); e.SetInject(on) }},
	} {
		switch s.v {
		case "":
		case "on", "off":
			s.set(s.v == "on")
		default:
			return e, fmt.Errorf("%s=%q, want on or off", s.name, s.v)
		}
	}
	return e, nil
}

// RootsEditResult is an edit's answer.
type RootsEditResult struct {
	Runner    RunnerKeyUser
	Label     string // of its enrolled key; "" = none
	Result    protocol.RootsEditResult
	LiveTasks int // remove_root: the runner's live tasks in that root
}

// EditRunnerRootsWith asks the runner target names (an id prefix, or the
// label of its enrolled key) for one change of its roots file.
func EditRunnerRootsWith(ctx context.Context, c *Client, target string, e protocol.RootsEdit) (protocol.RootsEditStatus, RootsEditResult, error) {
	r := protocol.RunnerRootsEditRequest{Edit: e}
	if !r.SetTarget([]byte(target)) {
		return 0, RootsEditResult{}, fmt.Errorf("runner name too long")
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerRootsEdit}}
	req.SetRunnerRootsEdit(r)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return 0, RootsEditResult{}, err
	}
	m := resp.RunnerRootsEdit()
	if resp.Kind != protocol.TaskControlKind_RunnerRootsEdit || m == nil {
		return 0, RootsEditResult{}, fmt.Errorf("unexpected response kind=%v", resp.Kind)
	}
	if m.StreamId == 0 {
		return m.Status, RootsEditResult{}, nil
	}
	var body protocol.RunnerRootsEditBody
	if err := ReadResponseBody(ctx, c.Transport(), m.StreamId, &body); err != nil {
		return m.Status, RootsEditResult{}, err
	}
	return m.Status, RootsEditResult{
		Runner: RunnerKeyUser{ID: body.Runner.Id, Hostname: string(body.Runner.Hostname)},
		Label:  string(body.Label), Result: body.Result, LiveTasks: int(body.LiveTasks),
	}, nil
}

// EditRunnerRoots is the short-lived form for the harness-cli binary.
func EditRunnerRoots(ctx context.Context, server objproto.ConnectionID, target string, e protocol.RootsEdit) (protocol.RootsEditStatus, RootsEditResult, error) {
	c, err := Dial(ctx, server, protocol.ClientSurface_Cli)
	if err != nil {
		return 0, RootsEditResult{}, fmt.Errorf("dial server: %w", err)
	}
	defer c.Close()
	return EditRunnerRootsWith(ctx, c, target, e)
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func rootModeSwitches(m protocol.TaskWorkMode) string {
	return fmt.Sprintf("(worktree=%s inject=%s)", onOff(!m.NoWorktree()), onOff(m.Inject()))
}

// RootsEditVerb is the command line's name of an edit.
func RootsEditVerb(op protocol.RootsEditOp) string {
	switch op {
	case protocol.RootsEditOp_AddRoot:
		return "runner roots add"
	case protocol.RootsEditOp_SetRoot:
		return "runner roots set"
	case protocol.RootsEditOp_RemoveRoot:
		return "runner roots rm"
	case protocol.RootsEditOp_SetDataRoutes:
		return "runner file-and-forward-routes"
	}
	return "runner max-tasks"
}

// UpdateRunnerFirst is what a runner from before the edits is told, wherever
// one is shown: the key in its file would keep such a runner from starting.
const UpdateRunnerFirst = `its build is from before this. Update the runner first, and only then write "remote_edit": true in its roots file: an older runner refuses a key it does not know and does not start`

// FormatRootsEdit renders an edit's answer; ok is false unless it was made.
// Every success says the entry as it is now.
func FormatRootsEdit(target string, e protocol.RootsEdit, st protocol.RootsEditStatus, res RootsEditResult) (string, bool) {
	who := res.Label
	if who == "" && res.Runner.ID != (protocol.RunnerID{}) {
		who = strings.TrimSpace(shortRunner(res.Runner.ID) + " " + res.Runner.Hostname)
	}
	if who == "" {
		who = target
	}
	path, msg := string(res.Result.Path), string(res.Result.Message)
	if st == protocol.RootsEditStatus_Done {
		switch e.Op {
		case protocol.RootsEditOp_AddRoot:
			return fmt.Sprintf("%s: added %s %s", who, path, rootModeSwitches(res.Result.Mode)), true
		case protocol.RootsEditOp_SetRoot:
			return fmt.Sprintf("%s: %s is now %s", who, path, rootModeSwitches(res.Result.Mode)), true
		case protocol.RootsEditOp_RemoveRoot:
			return fmt.Sprintf("%s: removed %s; %d live task(s) there go on", who, path, res.LiveTasks), true
		case protocol.RootsEditOp_SetDataRoutes:
			p := e.DataRoutes()
			return fmt.Sprintf("%s: file_and_forward_routes=%s: %s. %s", who, p, DataRoutesMeaning(p), protocol.DataRoutesOutOfScope), true
		}
		return fmt.Sprintf("%s: max_tasks=%d", who, res.Result.MaxTasks), true
	}
	verb := RootsEditVerb(e.Op)
	switch st {
	case protocol.RootsEditStatus_NotFound:
		return fmt.Sprintf("%s: no connected runner in your runner_edit reach has the id prefix (8-32 hex of the id= column) or key label %q", verb, target), false
	case protocol.RootsEditStatus_Ambiguous:
		return fmt.Sprintf("%s: more than one runner has the id prefix or key label %q; give more of the id", verb, target), false
	case protocol.RootsEditStatus_Unsupported:
		if e.Op == protocol.RootsEditOp_SetDataRoutes {
			return fmt.Sprintf("%s %s: refused: its build is from before this setting; update the runner first", verb, who), false
		}
		return fmt.Sprintf("%s %s: refused: %s", verb, who, UpdateRunnerFirst), false
	case protocol.RootsEditStatus_NoAnswer:
		return fmt.Sprintf("%s %s: no answer from the runner in time; the change may have been made (ls shows its roots)", verb, who), false
	case protocol.RootsEditStatus_NotSent:
		return fmt.Sprintf("%s %s: not sent: %s", verb, who, msg), false
	case protocol.RootsEditStatus_Refused, protocol.RootsEditStatus_NotEditable:
		return fmt.Sprintf("%s %s: refused: %s", verb, who, msg), false
	}
	return fmt.Sprintf("%s %s: %v %s", verb, who, st, msg), false
}

// RunnerRemoteEditStr is a row's remote_edit= value: whether the runner takes
// edits of its roots file. "unsupported" is a build from before them.
func RunnerRemoteEditStr(r protocol.RunnerInfo) string {
	switch {
	case !r.EditRoots():
		return "unsupported"
	case r.RemoteEdit():
		return "on"
	}
	return "off"
}

// RunnerRemoteEditHelp is how to make a runner take edits, "" for one that
// does. The file's path is the runner's to say (an edit it refuses names it).
func RunnerRemoteEditHelp(r protocol.RunnerInfo) string {
	switch RunnerRemoteEditStr(r) {
	case "unsupported":
		return "this runner cannot be edited from here: " + UpdateRunnerFirst
	case "off":
		return `this runner does not take edits from here: write "remote_edit": true at the top level of its roots file, on its machine (the file --roots-file names; a runner started with --roots has none)`
	}
	return ""
}

// RootSwitches is one root as an edit form shows it. Known is false for a
// runner that declared no per-root modes.
type RootSwitches struct {
	Path     string `json:"path"`
	Worktree bool   `json:"worktree"`
	Inject   bool   `json:"inject"`
	Known    bool   `json:"known"`
}

// RunnerRootSwitches are r's roots with their two switches, in its order.
func RunnerRootSwitches(r protocol.RunnerInfo) []RootSwitches {
	modes := rootModesJSON(r)
	out := make([]RootSwitches, len(r.AllowedRoots))
	for i, ar := range r.AllowedRoots {
		out[i].Path = string(ar.Path)
		if i < len(modes) {
			out[i].Worktree, out[i].Inject, out[i].Known = modes[i].Worktree, modes[i].Inject, true
		}
	}
	return out
}

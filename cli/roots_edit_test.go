package cli

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestRootsEditRequests(t *testing.T) {
	long := "/" + strings.Repeat("a", protocol.MaxRootsEditPathLen)
	for _, tc := range []struct {
		name string
		make func() (protocol.RootsEdit, error)
		bad  string // in the error; "" = accepted
	}{
		{"add", func() (protocol.RootsEdit, error) { return RootsAdd("/srv/x", "", "") }, ""},
		{"add, no path", func() (protocol.RootsEdit, error) { return RootsAdd("", "", "") }, "no path"},
		{"add, too long", func() (protocol.RootsEdit, error) { return RootsAdd(long, "", "") }, "at most"},
		{"add, a bad switch", func() (protocol.RootsEdit, error) { return RootsAdd("/srv/x", "yes", "") }, "want on or off"},
		{"set", func() (protocol.RootsEdit, error) { return RootsSet("/srv/x", "", "off") }, ""},
		{"set, nothing named", func() (protocol.RootsEdit, error) { return RootsSet("/srv/x", "", "") }, "nothing to change"},
		{"max 8192", func() (protocol.RootsEdit, error) { return MaxTasksEdit(8192) }, ""},
		{"routes", func() (protocol.RootsEdit, error) { return DataRoutesEdit("no-splice") }, ""},
		{"routes, no such word", func() (protocol.RootsEdit, error) { return DataRoutesEdit("nosplice") }, "no-direct or no-splice"},
		{"max 0", func() (protocol.RootsEdit, error) { return MaxTasksEdit(0) }, "1..8192"},
		{"max 65537", func() (protocol.RootsEdit, error) { return MaxTasksEdit(65537) }, "1..8192"},
	} {
		_, err := tc.make()
		if (tc.bad == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.bad) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.bad)
		}
	}
	// A switch not named is told apart from one that is off.
	e, _ := RootsSet("/srv/x", "", "off")
	if e.WorktreePresent() || !e.InjectPresent() || e.Inject() {
		t.Fatalf("set --inject=off: %+v", e)
	}
}

func TestFormatRootsEdit(t *testing.T) {
	add, _ := RootsAdd("/srv/repo", "", "")
	rm, _ := RootsRemove("/srv/repo")
	set, _ := RootsSet("/srv/repo", "off", "")
	max, _ := MaxTasksEdit(8)
	routes, _ := DataRoutesEdit("no-splice")
	res := RootsEditResult{Label: "gate-1", LiveTasks: 2, Result: protocol.RootsEditResult{MaxTasks: 8}}
	res.Result.SetPath([]byte("/srv/repo"))
	res.Result.Mode.SetInject(true)
	refused := RootsEditResult{Label: "gate-1"}
	refused.Result.SetMessage([]byte("because"))
	const done = protocol.RootsEditStatus_Done
	for _, tc := range []struct {
		e    protocol.RootsEdit
		st   protocol.RootsEditStatus
		res  RootsEditResult
		want string
		ok   bool
	}{
		{add, done, res, "gate-1: added /srv/repo (worktree=on inject=on)", true},
		{set, done, res, "gate-1: /srv/repo is now (worktree=on inject=on)", true},
		{rm, done, res, "gate-1: removed /srv/repo; 2 live task(s) there go on", true},
		{max, done, res, "gate-1: max_tasks=8", true},
		{routes, done, res, "gate-1: file_and_forward_routes=no-splice: splice is refused", true},
		{routes, done, res, "terminals, exec and git still pass through the server", true},
		{routes, protocol.RootsEditStatus_Unsupported, refused, "runner file-and-forward-routes gate-1: refused: its build is from before this setting", false},
		{add, protocol.RootsEditStatus_Refused, refused, "runner roots add gate-1: refused: because", false},
		{max, protocol.RootsEditStatus_NotEditable, refused, "runner max-tasks gate-1: refused: because", false},
		{add, protocol.RootsEditStatus_NotSent, refused, "not sent: because", false},
		{add, protocol.RootsEditStatus_NoAnswer, refused, "the change may have been made", false},
		{add, protocol.RootsEditStatus_Unsupported, refused, "Update the runner first", false},
		{add, protocol.RootsEditStatus_NotFound, RootsEditResult{}, `"typed"`, false},
		{add, protocol.RootsEditStatus_Ambiguous, RootsEditResult{}, "give more of the id", false},
	} {
		got, ok := FormatRootsEdit("typed", tc.e, tc.st, tc.res)
		if ok != tc.ok || !strings.Contains(got, tc.want) {
			t.Errorf("%v %v: %q %v, want %q %v", tc.e.Op, tc.st, got, ok, tc.want, tc.ok)
		}
	}
}

func TestRunnerRemoteEdit(t *testing.T) {
	for _, tc := range []struct {
		edits, agrees bool
		want, help    string
	}{
		{true, true, "on", ""},
		{true, false, "off", `write "remote_edit": true`},
		{false, false, "unsupported", "Update the runner first"},
	} {
		var r protocol.RunnerInfo
		r.SetEditRoots(tc.edits)
		r.SetRemoteEdit(tc.agrees)
		help := RunnerRemoteEditHelp(r)
		if got := RunnerRemoteEditStr(r); got != tc.want || (tc.help == "") != (help == "") || !strings.Contains(help, tc.help) {
			t.Errorf("%+v: %s %q", tc, got, help)
		}
	}
}

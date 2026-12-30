package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A runner's roots from the TUI (runner roots edit spec §7): E on a runner
// row, then add / change / remove a root or set max tasks.

func recordRoots(t *testing.T) *[]string {
	t.Helper()
	var got []string
	old := rootsEditCmd
	t.Cleanup(func() { rootsEditCmd = old })
	rootsEditCmd = func(_ *cli.Client, target string, e protocol.RootsEdit) tea.Cmd {
		sw := func(present, on bool) string {
			if !present {
				return "-"
			}
			return onOffWord(on)
		}
		got = append(got, fmt.Sprintf("%s %s %s wt=%s inj=%s max=%d", target[:min(len(target), 8)], cli.RootsEditVerb(e.Op), e.Path,
			sw(e.WorktreePresent(), e.Worktree()), sw(e.InjectPresent(), e.Inject()), e.MaxTasks))
		if e.Op == protocol.RootsEditOp_SetDataRoutes {
			got[len(got)-1] += " routes=" + e.DataRoutes().String()
		}
		return func() tea.Msg { return nil }
	}
	return &got
}

func rootsRunnerInfo(edits, agrees bool) protocol.RunnerInfo {
	r := protocol.RunnerInfo{Id: protocol.RunnerID{Id: [16]byte{0xaa}}, MaxTasks: 4}
	r.SetHostname([]byte("gate"))
	r.SetEditRoots(edits)
	r.SetRemoteEdit(agrees)
	r.SetDataRoutesKnown(true)
	var roots []protocol.AllowedRoot
	for _, p := range []string{"/srv/repo", "/srv/data"} {
		var ar protocol.AllowedRoot
		ar.SetPath([]byte(p))
		roots = append(roots, ar)
	}
	r.SetAllowedRoots(roots)
	var wt, plain protocol.TaskWorkMode
	wt.SetInject(true)
	plain.SetNoWorktree(true)
	r.SetRootModesPresent(true)
	r.SetRootModes([]protocol.TaskWorkMode{wt, plain})
	return r
}

func rootsApp(r protocol.RunnerInfo) *App {
	a := &App{cmdresult: NewCmdResult(), client: &cli.Client{}, width: 100, height: 40}
	a.runners.rowRunners = []protocol.RunnerInfo{r}
	a.rootsModal.openFor(&a.runners.rowRunners[0], 100, 36)
	return a
}

func (a *App) typeRoots(keys ...string) {
	for _, k := range keys {
		switch k {
		case "enter":
			a.inRootsModal(tea.KeyMsg{Type: tea.KeyEnter})
		case "tab":
			a.inRootsModal(tea.KeyMsg{Type: tea.KeyTab})
		case "esc":
			a.inRootsModal(tea.KeyMsg{Type: tea.KeyEsc})
		case "space":
			a.inRootsModal(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
		case "ctrl+u":
			a.inRootsModal(tea.KeyMsg{Type: tea.KeyCtrlU})
		default:
			a.inRootsModal(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		}
	}
}

func (a *App) rootsView() string { return a.rootsModal.View(a.rootsRunner()) }

func TestRootsModalSends(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		keys       []string
	}{
		{"add, the defaults", "aa000000 runner roots add /srv/new wt=on inj=on max=0", []string{"a", "/srv/new", "enter"}},
		{"add, inject follows worktree", "aa000000 runner roots add /srv/new wt=off inj=off max=0", []string{"a", "/srv/new", "tab", "space", "enter"}},
		{"add, inject chosen", "aa000000 runner roots add /srv/new wt=off inj=on max=0", []string{"a", "/srv/new", "tab", "tab", "space", "space", "tab", "tab", "space", "enter"}},
		{"change one switch", "aa000000 runner roots set /srv/repo wt=off inj=- max=0", []string{"enter", "space", "enter"}},
		{"change the other root", "aa000000 runner roots set /srv/data wt=- inj=on max=0", []string{"j", "enter", "tab", "space", "enter"}},
		{"remove", "aa000000 runner roots rm /srv/data wt=- inj=- max=0", []string{"jj", "x", "y"}},
		{"max tasks", "aa000000 runner max-tasks  wt=- inj=- max=12", []string{"m", "ctrl+u", "12", "enter"}},
		{"routes", "aa000000 runner file-and-forward-routes  wt=- inj=- max=0 routes=no-splice", []string{"f", "jj", "enter"}},
		{"routes, back one", "aa000000 runner file-and-forward-routes  wt=- inj=- max=0 routes=no-direct", []string{"f", "jjj", "k", "enter"}},
	} {
		got := recordRoots(t)
		a := rootsApp(rootsRunnerInfo(true, true))
		a.typeRoots(tc.keys...)
		if len(*got) != 1 || (*got)[0] != tc.want {
			t.Errorf("%s: sent %q, want %q\n%s", tc.name, *got, tc.want, a.rootsView())
		}
	}
}

func TestRootsModalSendsNothing(t *testing.T) {
	for _, tc := range []struct {
		name, says string
		keys       []string
	}{
		{"nothing changed", "nothing to change", []string{"enter", "enter"}},
		{"no path", "no path", []string{"a", "enter"}},
		{"max tasks 0", "want 1..8192", []string{"m", "ctrl+u", "0", "enter"}},
		{"max tasks, a word", "want 1-8192", []string{"m", "ctrl+u", "x", "enter"}},
		{"not removed", "nothing removed", []string{"x", "n"}},
	} {
		got := recordRoots(t)
		a := rootsApp(rootsRunnerInfo(true, true))
		a.typeRoots(tc.keys...)
		if v := a.rootsView(); len(*got) != 0 || !strings.Contains(v, tc.says) {
			t.Errorf("%s: sent %q; want none and %q in\n%s", tc.name, *got, tc.says, v)
		}
	}
}

// The form starts at the setting in use, says what the setting leaves out, and
// is not offered for a runner that has none.
func TestRootsModalRoutesForm(t *testing.T) {
	got := recordRoots(t)
	r := rootsRunnerInfo(true, true)
	r.SetRefuseSplice(true)
	a := rootsApp(r)
	a.typeRoots("f")
	if v := a.rootsView(); !strings.Contains(v, "▸ no-splice") || !strings.Contains(v, "terminals, exec") {
		t.Fatalf("the form:\n%s", v)
	}
	a.typeRoots("esc")
	old := rootsRunnerInfo(true, true)
	old.SetDataRoutesKnown(false)
	b := rootsApp(old)
	b.typeRoots("f")
	if v := b.rootsView(); len(*got) != 0 || !strings.Contains(v, "from before") {
		t.Fatalf("sent %q; an old build:\n%s", *got, v)
	}
}

// A runner that takes no edits: the list, what to do, and no control.
func TestRootsModalNotEditable(t *testing.T) {
	for _, tc := range []struct {
		edits bool
		says  string
	}{{true, "does not take edits"}, {false, "Update the runner"}} {
		got := recordRoots(t)
		a := rootsApp(rootsRunnerInfo(tc.edits, false))
		a.typeRoots("a", "x", "y", "m", "enter", "enter")
		v := strings.Join(strings.Fields(a.rootsView()), " ")
		if len(*got) != 0 || a.rootsModal.mode != rootsList || !strings.Contains(v, tc.says) || strings.Contains(v, "a add") || !strings.Contains(v, "/srv/data") {
			t.Errorf("edits=%v: sent %q mode %v\n%s", tc.edits, *got, a.rootsModal.mode, v)
		}
	}
}

// The removal counts the live tasks of that runner in that root only.
func TestRootsRemoveCountsLiveTasks(t *testing.T) {
	r := rootsRunnerInfo(true, true)
	row := func(b byte, repo string, onRunner bool) protocol.TaskInfo {
		ti := protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{b}}}
		ti.SetRepoPath([]byte(repo))
		if onRunner {
			r.ActiveTasks = append(r.ActiveTasks, protocol.ActiveTaskRef{TaskId: ti.Id})
		}
		return ti
	}
	rows := []protocol.TaskInfo{row(1, "/srv/repo", true), row(2, "/srv/repo", false), row(3, "/srv/data", true)}
	if n := liveTasksInRoot(rows, &r, "/srv/repo"); n != 1 {
		t.Fatalf("%d live tasks, want 1", n)
	}
}

// An answer is shown where the operator looks: made, the form closes; refused,
// it stays with what was typed.
func TestRootsModalAnswer(t *testing.T) {
	recordRoots(t)
	a := rootsApp(rootsRunnerInfo(true, true))
	a.typeRoots("a", "/srv/new", "enter")
	left := a.rootsModal.sent
	a.typeRoots("esc")
	if a.rootsModal.IsOpen() {
		t.Fatal("Esc did not close it while the runner is asked")
	}
	// Opened again and another edit sent: the first one's answer, and one to a
	// typed command, are not this edit's.
	a.onRunnerRoots(tea.KeyMsg{})
	a.typeRoots("a", "/srv/new", "enter")
	for _, from := range []int{left, 0} {
		a.rootsEdited(RootsEditedMsg{Text: "gate: added /srv/other", OK: true, From: from})
		if m := a.rootsModal; !m.sending || m.mode != rootsAdd || strings.Contains(a.rootsView(), "/srv/other") {
			t.Fatalf("answer %d taken for edit %d:\n%s", from, m.sent, a.rootsView())
		}
	}
	a.rootsEdited(RootsEditedMsg{Text: "refused: no such directory", From: a.rootsModal.sent})
	if v := a.rootsView(); !strings.Contains(v, "/srv/new") || !strings.Contains(v, "no such directory") {
		t.Fatalf("after a refusal:\n%s", v)
	}
	a.typeRoots("enter")
	a.rootsEdited(RootsEditedMsg{Text: "gate: added /srv/new", OK: true, From: a.rootsModal.sent})
	if a.rootsModal.mode != rootsList || !strings.Contains(a.rootsView(), "gate: added /srv/new") {
		t.Fatalf("after a success:\n%s", a.rootsView())
	}
}

// The last row removed while the cursor is on it: the marker moves up with the
// list, before any key.
func TestRootsModalMarksARowWhenTheListShrinks(t *testing.T) {
	a := rootsApp(rootsRunnerInfo(true, true))
	a.typeRoots("j")
	if v := a.rootsView(); !strings.Contains(v, "▸ worktree=off inject=off  /srv/data") {
		t.Fatalf("the second row is not marked:\n%s", v)
	}
	r := &a.runners.rowRunners[0]
	r.SetAllowedRoots(r.AllowedRoots[:1])
	r.SetRootModes((*r.RootModes())[:1])
	if v := a.rootsView(); !strings.Contains(v, "▸ worktree=on  inject=on   /srv/repo") {
		t.Fatalf("no row is marked:\n%s", v)
	}
}

// The typed line sends the same edit.
func TestTypedRunnerRoots(t *testing.T) {
	for line, want := range map[string]string{
		"runner roots add --worktree=off gate-1 /srv/x": "gate-1 runner roots add /srv/x wt=off inj=- max=0",
		"runner roots set --inject=on gate-1 /srv/x":    "gate-1 runner roots set /srv/x wt=- inj=on max=0",
		"runner roots rm gate-1 /srv/x":                 "gate-1 runner roots rm /srv/x wt=- inj=- max=0",
		"runner max-tasks gate-1 3":                     "gate-1 runner max-tasks  wt=- inj=- max=3",
	} {
		got := recordRoots(t)
		act, err := ParseCommand(line, "/cwd")
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		a := &App{cmdresult: NewCmdResult(), client: &cli.Client{}}
		verb.DispatchTUIAction[tea.Cmd](tuiVerbs{a}, act)
		if len(*got) != 1 || (*got)[0] != want {
			t.Errorf("%s: sent %q, want %q", line, *got, want)
		}
	}
}

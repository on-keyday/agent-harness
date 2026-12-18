package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// runner update from the TUI (runner-update spec §7): one confirmation that
// lists the tasks that end, then force.

type updateCall struct {
	ref   string
	force bool
}

func recordUpdates(t *testing.T) *[]updateCall {
	t.Helper()
	var got []updateCall
	old := runnerUpdateCmd
	t.Cleanup(func() { runnerUpdateCmd = old })
	runnerUpdateCmd = func(c *cli.Client, ref string, force bool) tea.Cmd {
		got = append(got, updateCall{ref, force})
		return func() tea.Msg { return nil }
	}
	return &got
}

func updRunner(id byte, host string, key byte, updater string, tasks ...byte) protocol.RunnerInfo {
	r := protocol.RunnerInfo{Id: protocol.RunnerID{Id: [16]byte{id}}}
	r.SetHostname([]byte(host))
	r.Key[0] = key
	for _, tb := range tasks {
		var ref protocol.ActiveTaskRef
		ref.TaskId.Id[0] = tb
		r.ActiveTasks = append(r.ActiveTasks, ref)
	}
	r.ActiveTasksLen = uint16(len(r.ActiveTasks))
	if updater != "" {
		var u protocol.RunnerKeyUser
		u.SetHostname([]byte(updater))
		r.SetUpdaterPresent(true)
		r.SetUpdater(u)
	}
	return r
}

func TestRunnerUpdateKeyConfirmsOnceWithTheTasks(t *testing.T) {
	got := recordUpdates(t)
	a := &App{cmdresult: NewCmdResult(), client: &cli.Client{}}
	target := updRunner(0xaa, "lab", 7, "gmk")
	sibling := updRunner(0xab, "lab", 7, "gmk", 0xcd) // the same key: the same machine
	other := updRunner(0xac, "gmk", 8, "", 0xee)
	relayed := updRunner(0xad, "guest", 9, "", 0xdd) // reached through the sibling: ends with it
	relayed.LinkVia = sibling.Id
	if cmd := a.startRunnerUpdate(target, []protocol.RunnerInfo{target, sibling, other, relayed}); cmd != nil {
		t.Fatal("a runner with an updater was asked before the confirmation")
	}
	if a.updateAsk == nil || !strings.Contains(a.updateAsk.prompt, "cd000000") || !strings.Contains(a.updateAsk.prompt, "dd000000") ||
		strings.Contains(a.updateAsk.prompt, "ee000000") ||
		!strings.Contains(a.updateAsk.prompt, "gmk") {
		t.Fatalf("question %+v", a.updateAsk)
	}
	a.inUpdateConfirm(keyMsg("y"))()
	if len(*got) != 1 || !(*got)[0].force || !strings.HasPrefix((*got)[0].ref, "aa") {
		t.Fatalf("sent %+v, want one forced update of aa…", *got)
	}
	if a.updateAsk != nil {
		t.Fatal("the question stays after y")
	}
}

func TestRunnerUpdateKeyWithoutTasksStillConfirms(t *testing.T) {
	got := recordUpdates(t)
	a := &App{cmdresult: NewCmdResult(), client: &cli.Client{}}
	target := updRunner(0xaa, "lab", 7, "gmk")
	a.startRunnerUpdate(target, []protocol.RunnerInfo{target})
	if a.updateAsk == nil {
		t.Fatal("no confirmation")
	}
	a.inUpdateConfirm(keyMsg("n"))
	if len(*got) != 0 || a.updateAsk != nil {
		t.Fatalf("n sent %+v / kept %+v", *got, a.updateAsk)
	}
}

// With no updater the server is asked anyway (the snapshot can be stale), and
// its no_updater answer is what the operator reads.
func TestRunnerUpdateKeyWithoutUpdaterAsksTheServer(t *testing.T) {
	got := recordUpdates(t)
	a := &App{cmdresult: NewCmdResult(), client: &cli.Client{}}
	target := updRunner(0xaa, "lab", 7, "")
	if cmd := a.startRunnerUpdate(target, []protocol.RunnerInfo{target}); cmd == nil {
		t.Fatal("nothing asked")
	}
	if a.updateAsk != nil || len(*got) != 1 || (*got)[0].force {
		t.Fatalf("question %+v, sent %+v", a.updateAsk, *got)
	}
}

func TestRunnerDetailNamesTheUpdater(t *testing.T) {
	if s := formatRunnerDetail(updRunner(0xaa, "lab", 7, "gmk")); !strings.Contains(s, "update:        gmk") {
		t.Fatalf("detail:\n%s", s)
	}
	if s := formatRunnerDetail(updRunner(0xaa, "lab", 7, "")); !strings.Contains(s, "update:        none") {
		t.Fatalf("detail:\n%s", s)
	}
}

func TestRunnerDetailShowsTheLastUpdate(t *testing.T) {
	r := updRunner(0xaa, "lab", 7, "gmk")
	if s := formatRunnerDetail(r); !strings.Contains(s, "last update:   none since the server started") {
		t.Fatalf("detail:\n%s", s)
	}
	r.SetLastUpdatePresent(true)
	r.SetLastUpdate(protocol.RunnerUpdateRecord{Command: protocol.UpdateCommandState_Exited, ExitCode: 3, Returned: protocol.UpdateReturnState_NotBack})
	if s := formatRunnerDetail(r); !strings.Contains(s, "exit 3, not back after 30m") {
		t.Fatalf("detail:\n%s", s)
	}
}

func TestCmdlineRunnerUpdateForce(t *testing.T) {
	got := recordUpdates(t)
	a := New(Config{})
	a.client = &cli.Client{}
	_ = (tuiVerbs{a}).RunnerUpdate(verb.RunnerUpdateAction{RunnerID: "aabbccdd", Force: true})
	if len(*got) != 1 || !(*got)[0].force || (*got)[0].ref != "aabbccdd" {
		t.Fatalf("sent %+v", *got)
	}
}

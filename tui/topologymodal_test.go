package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/topics"
)

func topologyApp(w, h, tasks int) *App {
	a := New(Config{})
	a.width, a.height = w, h
	r := protocol.RunnerInfo{Status: protocol.RunnerStatus_Busy, MaxTasks: 9, Link: protocol.RunnerLink_DialedIn}
	r.Id.Id[0] = 0xee
	r.SetHostname([]byte("a-machine-with-quite-a-long-hostname.example"))
	r.SetGoos([]byte("linux"))
	r.Cid.SetTransport([]byte("ws"))
	a.runnersSnapshot = []protocol.RunnerInfo{r}
	a.runners.SetRows(a.runnersSnapshot)
	var ts []protocol.TaskInfo
	for i := 1; i <= tasks; i++ {
		t := protocol.TaskInfo{Status: protocol.TaskStatus_Running, CreatedAt: uint64(i), AssignedTo: r.Id}
		t.Id.Id[0] = byte(i)
		ts = append(ts, t)
	}
	setAuditTasks(a, ts...)
	return a
}

// `#` opens it, enter on the fold lists the rest, enter on a task selects it
// in the tasks table.
func TestTopologyModalKeys(t *testing.T) {
	a := topologyApp(100, 40, 8)
	a.refreshTasksTable()
	a = press(t, a, runes("#"))
	if !a.topology.IsOpen() {
		t.Fatal("# did not open it")
	}
	if v := a.topology.View(); !strings.Contains(v, "3 more tasks") || !strings.Contains(v, "machines: 1 · runners: 1") {
		t.Fatalf("view:\n%s", v)
	}
	if k, _ := a.topology.Selected(); k != "machine" {
		t.Fatalf("cursor starts on %q", k)
	}
	a = press(t, a, runes("jjjjjjjjj"), enter) // stops on the last line, the fold
	if v := a.topology.View(); strings.Contains(v, "more tasks") && !strings.Contains(v, "01000000") {
		t.Fatalf("not unfolded:\n%s", v)
	}
	a = press(t, a, runes("jjjjjjjjj"))
	_, id := a.topology.Selected()
	if id != FormatTaskID(protocol.TaskID{Id: [16]byte{1}}) {
		t.Fatalf("last line is %q", id)
	}
	// A task that ends above the cursor does not move it to a neighbour.
	delete(a.tasksByID, FormatTaskID(protocol.TaskID{Id: [16]byte{5}}))
	a.refreshTasksTable()
	if _, got := a.topology.Selected(); got != id {
		t.Fatalf("cursor moved to %q", got)
	}
	a = press(t, a, enter)
	if a.topology.IsOpen() || a.tasks.SelectedID() != id || a.focus != focusTasks {
		t.Fatalf("enter on a task: open %v selected %q", a.topology.IsOpen(), a.tasks.SelectedID())
	}
	tuiVerbs{a: a}.Topology(verb.TopologyAction{})
	a = press(t, a, enter) // the machine
	if r := a.runners.SelectedRunner(); a.focus != focusRunners || r == nil || r.Id.Id[0] != 0xee {
		t.Fatalf("enter on a machine: focus %v runner %v", a.focus, r)
	}
}

func TestTopologyModalFits(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {120, 40}} {
		a := topologyApp(sz[0], sz[1], 60)
		a.openTopology()
		a.topology.Unfold(a.runnersSnapshot[0].Id.Hex())
		for range 80 {
			a.topology.Move(1)
		}
		v := a.topology.View()
		if w, h := lipgloss.Width(v), lipgloss.Height(v); w > sz[0] || h > a.overlayHeight() {
			t.Errorf("%v: drawn %dx%d", sz, w, h)
		}
		if !strings.Contains(v, "01000000") || !strings.Contains(v, "Esc: close") {
			t.Errorf("%v: the cursor's line or the footer is off screen:\n%s", sz, v)
		}
	}
}

// The doubt at the end of a long line is cut visibly and shown in full below.
func TestTopologyModalShowsTheCutText(t *testing.T) {
	a := topologyApp(80, 24, 0)
	a.runnersSnapshot[0].Link = protocol.RunnerLink_DialRecord
	a.runnersSnapshot[0].SetLinkTarget([]byte("ws:x:1-*"))
	a.runnersLimited = true
	a.openTopology()
	v := a.topology.View()
	flat := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "\n", " ").Replace(v)), "")
	if !strings.Contains(v, "…") || !strings.Contains(flat, "arelayyouarenotshownmaybebetween") {
		t.Errorf("view:\n%s", v)
	}
}

// A task that starts has its runner in the snapshot only, so the open overlay
// asks for one; a repeat of the same status does not.
func TestTopologyModalAsksForTheRunner(t *testing.T) {
	a := topologyApp(100, 40, 1)
	id := protocol.TaskID{Id: [16]byte{1}}
	ev := func(s protocol.TaskStatus) protocol.TaskStatusEvent {
		return protocol.TaskStatusEvent{TaskId: id, TaskStatus: s, Kind: protocol.StatusEventKind_TaskStarted}
	}
	asks := func(s protocol.TaskStatus) bool {
		_, cmd := a.Update(TaskEventMsg{Event: ev(s)})
		return cmd != nil
	}
	if asks(protocol.TaskStatus_Detached) {
		t.Fatal("closed, a status change sends nothing: the check below would prove nothing")
	}
	a.openTopology()
	if !asks(protocol.TaskStatus_Running) || asks(protocol.TaskStatus_Running) {
		t.Error("want a snapshot on the change only")
	}
}

func TestTopologyModalWithoutRunners(t *testing.T) {
	a := New(Config{})
	a.width, a.height = 80, 24
	a.runnersWithheld = true
	a.openTopology()
	if v := a.topology.View(); !strings.Contains(v, "runner_view") || strings.Contains(v, "runners: 0") {
		t.Errorf("withheld:\n%s", v)
	}
	a = press(t, a, enter, runes("j"), runes("q"))
	if a.topology.IsOpen() {
		t.Error("q did not close")
	}
	a.runnersWithheld = false
	a.openTopology()
	if v := a.topology.View(); !strings.Contains(v, "no runner is connected") || !strings.Contains(v, "runners: 0") {
		t.Errorf("none:\n%s", v)
	}
}

// The clients come from the conns snapshot and its events; enter opens the
// connection in the conns modal.
func TestTopologyModalClients(t *testing.T) {
	a := topologyApp(100, 40, 0)
	a.client = &cli.Client{}
	if cmd := a.openTopology(); cmd == nil {
		t.Fatal("the connections are not asked for")
	}
	if v := a.topology.View(); !strings.Contains(v, "not read yet") {
		t.Fatalf("before the snapshot:\n%s", v)
	}
	conn := func(cid string) protocol.ConnInfo {
		ci := protocol.ConnInfo{Role: protocol.ConnRole_Tui}
		ci.SetCid([]byte(cid))
		return ci
	}
	a.Update(ConnSnapshotMsg{Conns: []protocol.ConnInfo{conn("ws:192.0.2.1:1-1")}})
	a.Update(ConnStatusMsg{Event: protocol.ConnStatusEvent{Kind: protocol.StatusEventKind_ConnOpened, Info: conn("ws:192.0.2.2:2-2")}})
	if v := a.topology.View(); !strings.Contains(v, "addr=192.0.2.1") || !strings.Contains(v, "addr=192.0.2.2") || strings.Contains(v, "not read yet") {
		t.Fatalf("after it:\n%s", v)
	}
	if _, cmd := a.Update(SubscribedMsg{Topic: topics.ConnsStatus(), Resubscribed: true}); cmd == nil {
		t.Error("a resubscribe leaves the rows of the dead stream")
	}
	a = press(t, a, runes("jjjj"), enter)
	if a.topology.IsOpen() || !a.connsModal.IsOpen() || a.connsModal.selectedCID() != "ws:192.0.2.2:2-2" {
		t.Errorf("enter on a client: conns open %v on %q", a.connsModal.IsOpen(), a.connsModal.selectedCID())
	}
}

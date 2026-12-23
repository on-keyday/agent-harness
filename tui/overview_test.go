package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func fullOverview() cli.Overview {
	long := strings.Repeat("x", 200)
	o := cli.Overview{
		NeedsYouCount: 9, OperatorClients: 2, HostCount: 9, SlotCount: 30, ForwardCount: 9, TopicCount: 9, MsgTotal: 99,
		GroupCounts: map[string]int{"ready": 1, "working": 2, "no report": 3, "queued": 4, "finished": 5},
		HostsErr:    long, ForwardsErr: long, BoardErr: long, CapsRequestsErr: long,
		CapsRequestsPending: 9, CapsRequestTasks: 9,
	}
	for i := 0; i < cli.OverviewRowCap; i++ {
		row := cli.OverviewTask{ID: strings.Repeat("ab", 16), Repo: long, Badge: "wait:3m", Now: long}
		o.NeedsYou = append(o.NeedsYou, row)
		o.Live = append(o.Live, row)
		o.Hosts = append(o.Hosts, cli.OverviewHost{Hostname: long, Goos: "linux"})
		o.Forwards = append(o.Forwards, cli.OverviewForward{ID: 1, Dir: "-L", Spec: long, TaskID: strings.Repeat("cd", 16), Repo: long})
		o.Topics = append(o.Topics, cli.OverviewTopic{Name: long, MsgCount: 3, Head: long})
		o.CapsRequests = append(o.CapsRequests, cli.OverviewCapsRequest{TaskID: strings.Repeat("ef", 16), Repo: long, Wanted: long})
	}
	return o
}

// Every section full, every error set, every string too long: the overlay
// still fits the TUI's minimum terminal less the App's header row, and
// scrolls so the cursor stays on screen down to the last row.
func TestOverviewViewFits80x24(t *testing.T) {
	m := NewOverviewModel()
	m.SetSize(80, 23)
	m.Open()
	m.Apply(fullOverview(), false, false)
	check := func() {
		lines := strings.Split(m.View(), "\n")
		if len(lines) > 23 {
			t.Fatalf("%d lines:\n%s", len(lines), m.View())
		}
		for i, l := range lines {
			if w := lipgloss.Width(l); w > 80 {
				t.Errorf("line %d is %d cells: %q", i, w, l)
			}
		}
		if cur := fitCells(m.rows[m.cursor].text, 80); !strings.Contains(m.View(), cur) {
			t.Fatalf("cursor row %d %q scrolled off:\n%s", m.cursor, cur, m.View())
		}
	}
	check()
	for i := 0; i < len(m.rows); i++ {
		m = m.Update(tea.KeyMsg{Type: tea.KeyDown})
		check()
	}
	if m.cursor != len(m.rows)-1 {
		t.Fatalf("cursor stopped at %d of %d rows", m.cursor, len(m.rows))
	}
}

// A poll result or tick of a generation the overlay has left is dropped, so
// closing it stops the chain.
func TestOverviewPollStopsOnClose(t *testing.T) {
	a := New(Config{})
	g := a.overview.Open()
	a.overview.Close()
	if _, cmd := a.Update(overviewTickMsg{gen: g}); cmd != nil {
		t.Error("a tick after close re-armed the poll")
	}
	if _, cmd := a.Update(OverviewFetchMsg{gen: g}); cmd != nil {
		t.Error("a result after close re-armed the poll")
	}
	g2 := a.overview.Open()
	if _, cmd := a.Update(overviewTickMsg{gen: g2 - 1}); cmd != nil {
		t.Error("a stale generation's tick re-armed the poll")
	}
}

func TestOverviewEnterTaskSelects(t *testing.T) {
	a := New(Config{})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	mk := func(b byte) protocol.TaskInfo {
		var ti protocol.TaskInfo
		ti.Id.Id[0] = b
		ti.Kind = protocol.TaskKind_Interactive
		ti.Status = protocol.TaskStatus_Running
		ti.CreatedAt = uint64(b) * 1e9
		return ti
	}
	a.Update(SnapshotMsg{Tasks: []protocol.TaskInfo{mk(0x11), mk(0x22)}})
	want := FormatTaskID(mk(0x11).Id)
	a.overview.Open()
	a.rebuildOverview()
	found := false
	for i := 0; i < 30; i++ {
		if kind, key := a.overview.Selected(); kind == "task" && key == want {
			found = true
			break
		}
		a.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	if !found {
		t.Fatalf("no task row for %s in:\n%s", want, a.overview.View())
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if a.overview.IsOpen() {
		t.Fatal("enter left the overlay open")
	}
	if got := a.tasks.SelectedID(); got != want || a.focus != focusTasks {
		t.Errorf("selected %q focus %v, want %q on the tasks table", got, a.focus, want)
	}
}

// Esc closes, like every overlay.
func TestOverviewEscCloses(t *testing.T) {
	a := New(Config{})
	a.overview.Open()
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if a.overview.IsOpen() {
		t.Fatal("esc left the overlay open")
	}
}

// The TUI rows carry the same escaping as the CLI: no raw control byte from a
// topic name, hostname or error reaches the overlay's text.
func TestOverviewRowsEscapeForeignText(t *testing.T) {
	o := cli.BuildOverview(cli.OverviewInput{
		Topics:    []cli.BoardTopicRow{{Name: "evil\x1b[2J\ntopic", MsgCount: 1}},
		TopicsErr: errors.New("x\x1b[2J"),
	}, time.Now())
	for _, r := range overviewRows(o, false, false) {
		if strings.ContainsAny(r.text, "\x1b\n") {
			t.Errorf("raw control byte in row %q", r.text)
		}
	}
}

// Before the first fetch of conns, forwards and the board, those counts are
// not zero -- they are unknown, and the overlay says so.
func TestOverviewUnfetchedShowsNoZeros(t *testing.T) {
	a := New(Config{})
	a.overview.Open()
	a.rebuildOverview()
	v := a.overview.View()
	for _, bad := range []string{"forwards: 0", "board: 0 topics", "0 operator clients"} {
		if strings.Contains(v, bad) {
			t.Errorf("unmeasured %q shown as a measurement:\n%s", bad, v)
		}
	}
	a.Update(OverviewFetchMsg{gen: a.overview.Gen()})
	if v := a.overview.View(); !strings.Contains(v, "forwards: 0") {
		t.Errorf("after a fetch the zero is a measurement and must show:\n%s", v)
	}
}

// A tick that finds the TUI disconnected keeps the chain alive, so the
// overlay resumes refreshing after a reconnect.
func TestOverviewPollSurvivesDisconnect(t *testing.T) {
	a := New(Config{})
	g := a.overview.Open()
	if _, cmd := a.Update(overviewTickMsg{gen: g}); cmd == nil {
		t.Fatal("a tick while disconnected ended the poll chain")
	}
}

// The caps-request line is unknown ("…") until the App's list answers, then
// counts the pending entries; enter on it opens the J modal.
func TestOverviewCapsRequestsLine(t *testing.T) {
	a := New(Config{})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.overview.Open()
	a.rebuildOverview()
	if v := a.overview.View(); !strings.Contains(v, "caps requests: … (J)") || strings.Contains(v, "caps requests: 0") {
		t.Fatalf("unread list shown as a count:\n%s", v)
	}
	row := protocol.CapsRequestRow{Bit: protocol.Capability_FileRead, EntryState: protocol.CapsRequestState_Pending}
	row.TaskId.Id[0] = 0x33
	a.Update(CapsRequestListMsg{Rows: []protocol.CapsRequestRow{row}})
	v := a.overview.View()
	if !strings.Contains(v, "caps requests: 1 pending on 1 tasks (J)") || !strings.Contains(v, "33000000  wanted=file_read") {
		t.Fatalf("after the list answered:\n%s", v)
	}
	for i := 0; i < 30; i++ {
		if kind, _ := a.overview.Selected(); kind == "header:caps-requests" {
			break
		}
		a.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if a.overview.IsOpen() || !a.capsRequests.IsOpen() {
		t.Errorf("enter on the caps-request line: overview open %v, J modal open %v", a.overview.IsOpen(), a.capsRequests.IsOpen())
	}
}

// A runner list withheld for want of runner_view (runner-view spec D7) heads
// the hosts section with the reason, not with "hosts: 0 (0 slots …)".
func TestOverviewHostsWithheldSaysWhy(t *testing.T) {
	for _, withheld := range []bool{false, true} {
		o := cli.BuildOverview(cli.OverviewInput{RunnersWithheld: withheld}, time.Now())
		var head string
		for _, r := range overviewRows(o, false, false) {
			if strings.HasPrefix(r.text, "hosts:") {
				head = r.text
			}
		}
		if got := strings.Contains(head, cli.RunnersWithheldNote); got != withheld {
			t.Errorf("withheld=%v: hosts head %q", withheld, head)
		}
	}
}

// A board not read for want of board_observe says so instead of "0 topics",
// and is not an error row; its line can still be selected. Before the first
// fetch it is unknown ("…"), as any other count.
func TestOverviewBoardWithheldSaysWhy(t *testing.T) {
	a := New(Config{})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.overview.Open()
	a.rebuildOverview()
	if v := a.overview.View(); !strings.Contains(v, "board: …") {
		t.Fatalf("before a fetch:\n%s", v)
	}
	a.Update(OverviewFetchMsg{gen: a.overview.Gen(), TopicsWithheld: true})
	v := a.overview.View()
	if !strings.Contains(v, "board: "+cli.BoardWithheldNote) || strings.Contains(v, "0 topics") || strings.Contains(v, "error:") {
		t.Errorf("withheld:\n%s", v)
	}
	a.Update(OverviewFetchMsg{gen: a.overview.Gen()})
	if v := a.overview.View(); !strings.Contains(v, "board: 0 topics") {
		t.Errorf("a board that was read and is empty is a zero:\n%s", v)
	}
	a.Update(OverviewFetchMsg{gen: a.overview.Gen(), TopicsWithheld: true})
	for i := 0; i < 30; i++ {
		if kind, _ := a.overview.Selected(); kind == "header:board" {
			return
		}
		a.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	t.Error("the withheld board line cannot be selected")
}

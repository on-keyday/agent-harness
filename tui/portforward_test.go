package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestPortForwardModal_OpenClose(t *testing.T) {
	var m PortForwardModal
	if m.IsOpen() {
		t.Fatal("new modal should be closed")
	}
	m.Open("abc123")
	if !m.IsOpen() || m.TaskID() != "abc123" {
		t.Fatalf("after Open: open=%v task=%q", m.IsOpen(), m.TaskID())
	}
	m.Close()
	if m.IsOpen() {
		t.Fatal("after Close: should be closed")
	}
}

func TestSelectForwards_ByTaskAndDirection(t *testing.T) {
	m := map[int]*PortForwardSession{
		1: {ID: 1, TaskID: "a", Direction: ForwardLocal, Spec: "8080:h:80"},
		2: {ID: 2, TaskID: "a", Direction: ForwardLocal, Spec: "9090:h:90"},
		3: {ID: 3, TaskID: "a", Direction: ForwardRemote, Spec: "1:h:2"},
		4: {ID: 4, TaskID: "b", Direction: ForwardLocal, Spec: "7:h:7"},
	}
	local := selectForwards(m, "a", ForwardLocal)
	if len(local) != 2 || local[0].ID != 1 || local[1].ID != 2 {
		t.Fatalf("local for a: %+v", local)
	}
	if got := selectForwards(m, "a", ForwardRemote); len(got) != 1 || got[0].ID != 3 {
		t.Fatalf("remote for a: %+v", got)
	}
	if got := selectForwards(m, "z", ForwardLocal); len(got) != 0 {
		t.Fatalf("unknown task: %+v", got)
	}
}

func TestForwardPicker_Pick(t *testing.T) {
	var p ForwardPicker
	p.Open(ForwardLocal, []*PortForwardSession{{ID: 10, Spec: "a"}, {ID: 20, Spec: "b"}})
	if !p.IsOpen() {
		t.Fatal("picker should be open")
	}
	if got := p.Pick("1"); got == nil || got.ID != 10 {
		t.Fatalf("Pick(1) = %+v", got)
	}
	if got := p.Pick("2"); got == nil || got.ID != 20 {
		t.Fatalf("Pick(2) = %+v", got)
	}
	if p.Pick("3") != nil {
		t.Fatal("Pick(3) out of range should be nil")
	}
	if p.Pick("x") != nil {
		t.Fatal("Pick(non-digit) should be nil")
	}
	p.Close()
	if p.IsOpen() {
		t.Fatal("picker should be closed")
	}
}

func TestPortForwardModal_RemoteMode(t *testing.T) {
	var m PortForwardModal
	m.OpenMode("t", ForwardRemote)
	if m.Mode() != ForwardRemote {
		t.Fatalf("mode = %v, want remote", m.Mode())
	}
}

// TestForwardLifecycle_StoppedRemovesEntry guards the bug where a finished/failed
// forward stayed in activeForwards and kept showing in the stop picker.
func TestForwardLifecycle_StoppedRemovesEntry(t *testing.T) {
	a := New(Config{})
	m, _ := a.Update(PortForwardStartedMsg{ID: 1, TaskID: "abcdef", Direction: ForwardRemote, Spec: "8080:h:80"})
	a = m.(*App)
	if len(a.activeForwards) != 1 {
		t.Fatalf("after start: want 1 active, got %d", len(a.activeForwards))
	}
	m, _ = a.Update(PortForwardStoppedMsg{ID: 1, TaskID: "abcdef"})
	a = m.(*App)
	if len(a.activeForwards) != 0 {
		t.Fatalf("after stop: want 0 active (entry should be removed), got %d", len(a.activeForwards))
	}
	if got := selectForwards(a.activeForwards, "abcdef", ForwardRemote); len(got) != 0 {
		t.Fatalf("stop picker should be empty, got %d", len(got))
	}
}

func TestForwardsModal_OpenClose(t *testing.T) {
	m := NewForwardsModal()
	if m.IsOpen() {
		t.Fatal("new modal should be closed")
	}
	m.Open()
	if !m.IsOpen() {
		t.Fatal("after Open: should be open")
	}
	m.Close()
	if m.IsOpen() {
		t.Fatal("after Close: should be closed")
	}
}

// TestForwardsModalApplySnapshot guards the server-backed rendering: columns
// built from cli.PortForwardDirFlag / pfShortID / cli.PortForwardSpecString /
// cli.PortForwardOrigin, and SelectedID reading the id under the (default,
// top-row) cursor. "8080" and "6001" also appear inside the spec cell, so
// they don't actually pin the id column — the id and origin cells are pinned
// separately below via portForwardInfoRow, indexed by column, immune to that
// ambiguity (and to bubbles/table's column-width truncation, which a raw
// substring-of-View() check can't distinguish from "value never rendered").
func TestForwardsModalApplySnapshot(t *testing.T) {
	m := NewForwardsModal()
	m.SetSize(120, 40)
	var a, b protocol.PortForwardInfo
	a.ForwardId = 1
	a.Direction = protocol.PortForwardDirection_Local
	a.SetBindAddr([]byte("127.0.0.1"))
	a.BindPort = 8080
	a.SetTargetHost([]byte("svc"))
	a.TargetPort = 80
	a.Origin = protocol.OperatorOn(protocol.ClientSurface_Tui)
	a.SetOriginCid([]byte("ws:10.0.0.1:1-1"))
	b.ForwardId = 2
	b.Direction = protocol.PortForwardDirection_Remote
	b.SetBindAddr([]byte("127.0.0.1"))
	b.BindPort = 6001
	b.SetTargetHost([]byte("localhost"))
	b.TargetPort = 6000
	b.Origin = protocol.OperatorOn(protocol.ClientSurface_Cli)
	b.SetOriginCid([]byte("ws:10.0.0.2:2-2"))
	m.ApplySnapshot([]protocol.PortForwardInfo{a, b})
	m.Open()

	view := m.View()
	for _, want := range []string{"-L", "-R", "8080", "6001", "(2)", "ws:10.0.0.1:1-1", "ws:10.0.0.2:2-2"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
	if id, ok := m.SelectedID(); !ok || id != 1 {
		t.Errorf("SelectedID() = (%d,%v), want (1,true)", id, ok)
	}

	// Pin the id and origin cells directly (column-indexed, not a substring
	// search over the rendered view).
	// Cells are addressed by COLUMN NAME, not by a literal index: the columns
	// have already moved once (the traffic ones landed before origin), and a
	// hard-coded 4 turns the next such change into a test failure that says
	// nothing about what broke.
	origin := forwardColIndex(t, "origin")
	id := forwardColIndex(t, "id")
	rowA := portForwardInfoRow(&a, "")
	if rowA[id] != "1" {
		t.Errorf("a: id cell = %q, want %q", rowA[id], "1")
	}
	if !strings.Contains(rowA[origin], "tui") || !strings.Contains(rowA[origin], "ws:10.0.0.1:1-1") {
		t.Errorf("a: origin cell = %q, want kind %q + cid %q", rowA[origin], "tui", "ws:10.0.0.1:1-1")
	}
	rowB := portForwardInfoRow(&b, "")
	if rowB[id] != "2" {
		t.Errorf("b: id cell = %q, want %q", rowB[id], "2")
	}
	if !strings.Contains(rowB[origin], "cli") || !strings.Contains(rowB[origin], "ws:10.0.0.2:2-2") {
		t.Errorf("b: origin cell = %q, want kind %q + cid %q", rowB[origin], "cli", "ws:10.0.0.2:2-2")
	}
}

// forwardColIndex resolves a column title to its position, and fails loudly if
// the column is gone — which is a real change worth failing on, unlike a
// reordering.
func forwardColIndex(t *testing.T, title string) int {
	t.Helper()
	m := NewForwardsModal()
	for i, c := range m.baseCols {
		if c.Title == title {
			return i
		}
	}
	t.Fatalf("forwards pane has no %q column", title)
	return -1
}

// Every row must have exactly one cell per column. bubbles' renderRow indexes
// row[i] per column, so a mismatch is an index-out-of-range panic at draw time
// rather than a visible defect.
func TestForwardRowHasOneCellPerColumn(t *testing.T) {
	var fi protocol.PortForwardInfo
	fi.SetBindAddr([]byte("127.0.0.1"))
	fi.SetTargetHost([]byte("localhost"))
	fi.SetOriginCid([]byte("ws:abc"))
	if got, want := len(portForwardInfoRow(&fi, "")), len(NewForwardsModal().baseCols); got != want {
		t.Fatalf("row has %d cells, columns %d", got, want)
	}
}

// A link has no connections: its conns cell is empty, gated on the direction,
// while an idle tcp row still says 0/0. Same cell count either way.
func TestForwardsModalLinkRowConnsEmpty(t *testing.T) {
	var link protocol.PortForwardInfo
	link.Direction = protocol.PortForwardDirection_Link
	link.Protocol = protocol.ForwardProtocol_Ip
	var tcp protocol.PortForwardInfo
	connsCol := forwardColIndex(t, "conns")
	if got := portForwardInfoRow(&link, "")[connsCol]; got != "" {
		t.Fatalf("link conns cell = %q, want empty", got)
	}
	if got := portForwardInfoRow(&tcp, "")[connsCol]; got != "0/0" {
		t.Fatalf("tcp conns cell = %q, want 0/0", got)
	}
	if len(portForwardInfoRow(&link, "")) != len(NewForwardsModal().baseCols) {
		t.Fatal("a link row has a different cell count")
	}
}

func TestForwardsModalEmpty(t *testing.T) {
	m := NewForwardsModal()
	m.SetSize(80, 24)
	m.ApplySnapshot(nil)
	m.Open()
	if !strings.Contains(m.View(), "no active forwards") {
		t.Errorf("empty view should say 'no active forwards':\n%s", m.View())
	}
	if _, ok := m.SelectedID(); ok {
		t.Error("SelectedID() should report false on an empty list")
	}
}

// TestForwardsModalKey_NotConnected guards the `f` key's client guard: with no
// client bound (initial connect still pending), pressing `f` must not dispatch
// DoListForwards (that closure would nil-panic on execute — see
// app_noclient_test.go for the same pattern on cmdline actions) and must leave
// the modal closed with a visible notice.
func TestForwardsModalKey_NotConnected(t *testing.T) {
	a := New(Config{}) // client is nil (BindClient never called)
	m, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	a = m.(*App)
	if a.forwardsModal.IsOpen() {
		t.Fatal("`f` with no client should not open the forwards modal")
	}
	if cmd != nil {
		t.Fatal("`f` with no client should not dispatch a command")
	}
	if !strings.Contains(strings.Join(a.cmdresult.lines, "\n"), "not connected") {
		t.Errorf("expected a 'not connected' notice, got:\n%s", strings.Join(a.cmdresult.lines, "\n"))
	}
}

// TestForwardsModalKey_EscCloses guards that Esc still closes the modal once
// open (bypassing the network fetch by opening it directly).
func TestForwardsModalKey_EscCloses(t *testing.T) {
	a := New(Config{})
	a.forwardsModal.Open()
	m, _ := a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	a = m.(*App)
	if a.forwardsModal.IsOpen() {
		t.Fatal("Esc should close the forwards modal")
	}
}

// TestForwardsModalKey_ConnectedOpensAndFetches guards the complement of
// TestForwardsModalKey_NotConnected: with a client bound, `f` must both open
// the modal AND dispatch the fetch (DoListForwards) — the predecessor to this
// test only asserted the two halves separately (open, via the old
// SetSessions-based flow; not-connected, in isolation), so a regression that
// opened the modal without ever fetching would have passed unnoticed.
func TestForwardsModalKey_ConnectedOpensAndFetches(t *testing.T) {
	a := New(Config{})
	a.client = &cli.Client{} // non-nil is enough; the returned cmd is never executed
	m, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	a = m.(*App)
	if !a.forwardsModal.IsOpen() {
		t.Fatal("`f` with a client should open the forwards modal")
	}
	if cmd == nil {
		t.Fatal("`f` with a client should dispatch a fetch (DoListForwards)")
	}
}

// forwardsModalTwoRows builds a modal open with two rows, for the key-routing
// tests below (confirm, navigation) that need a real selection.
func forwardsModalTwoRows() ForwardsModal {
	m := NewForwardsModal()
	m.SetSize(120, 40)
	var a, b protocol.PortForwardInfo
	a.ForwardId = 1
	a.SetBindAddr([]byte("127.0.0.1"))
	a.BindPort = 8080
	a.SetTargetHost([]byte("svc"))
	a.TargetPort = 80
	b.ForwardId = 2
	b.SetBindAddr([]byte("127.0.0.1"))
	b.BindPort = 9090
	b.SetTargetHost([]byte("svc2"))
	b.TargetPort = 90
	m.ApplySnapshot([]protocol.PortForwardInfo{a, b})
	m.Open()
	return m
}

// TestForwardsModalKey_NavigationDoesNotKill is the regression test for the
// finding this task exists to fix: `k`/`j` are bubbles/table's own
// LineUp/LineDown bindings (table.go DefaultKeyMap) and must reach the
// table untouched — neither may dispatch a kill or arm a confirmation. Before
// this fix, `k` was intercepted ahead of the table and killed the row under
// the cursor outright, with no confirmation, reachable by a navigation
// reflex.
func TestForwardsModalKey_NavigationDoesNotKill(t *testing.T) {
	a := New(Config{})
	a.client = &cli.Client{}
	a.forwardsModal = forwardsModalTwoRows()

	for _, key := range []string{"j", "k"} {
		m, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
		a = m.(*App)
		if cmd != nil {
			t.Fatalf("%q (table navigation) must not dispatch a kill", key)
		}
		if a.forwardsModal.IsConfirming() {
			t.Fatalf("%q (table navigation) must not arm a kill confirmation", key)
		}
		if !a.forwardsModal.IsOpen() {
			t.Fatalf("%q must not close the modal", key)
		}
	}
}

// TestForwardsModalKey_XArmsConfirmation guards that `x` does not kill
// immediately — it only arms the y/n prompt. No command may be dispatched at
// this point: the kill is not yet confirmed.
func TestForwardsModalKey_XArmsConfirmation(t *testing.T) {
	a := New(Config{})
	a.client = &cli.Client{}
	a.forwardsModal = forwardsModalTwoRows()

	m, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	a = m.(*App)
	if cmd != nil {
		t.Fatal("`x` alone must not dispatch a kill — it only arms the confirmation")
	}
	if !a.forwardsModal.IsConfirming() {
		t.Fatal("`x` should arm the kill confirmation")
	}
	if !a.forwardsModal.IsOpen() {
		t.Fatal("`x` must not close the modal")
	}
}

// TestForwardsModalKey_XThenNCancelsWithoutKilling is the human-mandated
// confirm-gate test: "x then n must not kill". Esc is checked too, since
// CancelKillConfirm's key set is {n, N, esc}.
func TestForwardsModalKey_XThenNCancelsWithoutKilling(t *testing.T) {
	for _, cancelKey := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune{'n'}},
		{Type: tea.KeyRunes, Runes: []rune{'N'}},
		{Type: tea.KeyEsc},
	} {
		a := New(Config{})
		a.client = &cli.Client{}
		a.forwardsModal = forwardsModalTwoRows()

		m, _ := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
		a = m.(*App)
		if !a.forwardsModal.IsConfirming() {
			t.Fatalf("setup: `x` should have armed the confirmation (cancel key %v)", cancelKey)
		}

		m, cmd := a.Update(cancelKey)
		a = m.(*App)
		if cmd != nil {
			t.Fatalf("cancel key %v must not dispatch a kill", cancelKey)
		}
		if a.forwardsModal.IsConfirming() {
			t.Fatalf("cancel key %v should clear the pending confirmation", cancelKey)
		}
		if !a.forwardsModal.IsOpen() {
			t.Fatalf("cancel key %v must cancel the confirm, not close the whole modal", cancelKey)
		}
	}
}

// TestForwardsModalKey_XThenYDispatchesKill: the confirmed-kill path — once
// armed, `y` (or `Y`) dispatches the kill and clears the pending state.
func TestForwardsModalKey_XThenYDispatchesKill(t *testing.T) {
	a := New(Config{})
	a.client = &cli.Client{}
	a.forwardsModal = forwardsModalTwoRows()

	m, _ := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	a = m.(*App)
	if !a.forwardsModal.IsConfirming() {
		t.Fatal("setup: `x` should have armed the confirmation")
	}

	m, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	a = m.(*App)
	if cmd == nil {
		t.Fatal("`y` after `x` should dispatch the kill")
	}
	if a.forwardsModal.IsConfirming() {
		t.Fatal("`y` should clear the pending confirmation")
	}
}

// TestPortForwardRegisteredMsg_BackfillsForwardID guards the async id handoff
// a local (-L) forward needs: PortForwardStartedMsg carries ForwardID=0 (not
// yet known), and PortForwardRegisteredMsg fills it in once cli.RunForward's
// registration completes.
func TestPortForwardRegisteredMsg_BackfillsForwardID(t *testing.T) {
	a := New(Config{})
	m, _ := a.Update(PortForwardStartedMsg{ID: 1, TaskID: "abcdef", Direction: ForwardLocal, Spec: "8080:h:80"})
	a = m.(*App)
	if a.activeForwards[1].ForwardID != 0 {
		t.Fatalf("before registration: ForwardID = %d, want 0", a.activeForwards[1].ForwardID)
	}
	m, _ = a.Update(PortForwardRegisteredMsg{ID: 1, ForwardID: 42})
	a = m.(*App)
	if a.activeForwards[1].ForwardID != 42 {
		t.Fatalf("after registration: ForwardID = %d, want 42", a.activeForwards[1].ForwardID)
	}
}

// TestKillLocalForward_UnregisteredForwardWarns guards the ForwardID==0 race
// window for a just-started local forward: killLocalForward must not dispatch
// (there is no id to kill yet) and must explain why.
func TestKillLocalForward_UnregisteredForwardWarns(t *testing.T) {
	a := New(Config{})
	a.client = &cli.Client{} // non-nil is enough; the returned cmd is never executed
	sess := &PortForwardSession{ID: 1, TaskID: "abc", Direction: ForwardLocal, Spec: "8080:h:80", ForwardID: 0}
	if cmd := a.killLocalForward(sess); cmd != nil {
		t.Fatal("killLocalForward with ForwardID==0 should not dispatch")
	}
	if !strings.Contains(strings.Join(a.cmdresult.lines, "\n"), "not fully registered") {
		t.Error("expected a 'not fully registered' notice")
	}
}

// TestKillLocalForward_RoutesThroughKillRPC guards that a registered forward
// dispatches through DoKillForward rather than calling sess.Cancel directly —
// the "exactly one way to stop a forward" requirement.
func TestKillLocalForward_RoutesThroughKillRPC(t *testing.T) {
	a := New(Config{})
	a.client = &cli.Client{}
	cancelled := false
	sess := &PortForwardSession{
		ID: 1, TaskID: "abc", Direction: ForwardLocal, Spec: "8080:h:80", ForwardID: 42,
		Cancel: func() { cancelled = true },
	}
	if cmd := a.killLocalForward(sess); cmd == nil {
		t.Fatal("killLocalForward with a registered forward should dispatch a kill command")
	}
	if cancelled {
		t.Error("killLocalForward must not call sess.Cancel directly — the RPC is the only stop path")
	}
}

// TestForwardKillResultMsg_RefreshesOnlyWhenModalOpen guards the "x, y ...
// followed by a refresh" requirement: a re-fetch is dispatched only while the
// forwards modal is actually open (a cmdline `forward kill` with the modal
// closed should not pay for an unwanted extra round trip).
func TestForwardKillResultMsg_RefreshesOnlyWhenModalOpen(t *testing.T) {
	a := New(Config{})
	a.client = &cli.Client{}

	m, cmd := a.Update(ForwardKillResultMsg{ID: 7})
	a = m.(*App)
	if cmd != nil {
		t.Fatal("kill result with modal closed should not dispatch a refresh")
	}
	if !strings.Contains(strings.Join(a.cmdresult.lines, "\n"), "killed") {
		t.Error("expected a 'killed' confirmation line")
	}

	a.forwardsModal.Open()
	_, cmd = a.Update(ForwardKillResultMsg{ID: 7})
	if cmd == nil {
		t.Fatal("kill result with modal open should dispatch a refresh")
	}
}

// TestForwardKillResultMsg_ShowsTaskAndSpec guards that kill feedback names
// what was killed, not just its server-assigned integer id — the old line
// was "forward cancelled: <task>  -L 8080:h:80"; a bare "forward 17 killed"
// gives no correlation between what the operator picked and what was
// confirmed. TaskID/Spec are optional (empty for a bare cmdline `forward
// kill <id>`, where there is nothing to echo beyond the id itself).
func TestForwardKillResultMsg_ShowsTaskAndSpec(t *testing.T) {
	a := New(Config{})
	m, _ := a.Update(ForwardKillResultMsg{ID: 7, TaskID: "abcdef012345", Spec: "-L 8080:h:80"})
	a = m.(*App)
	got := strings.Join(a.cmdresult.lines, "\n")
	for _, want := range []string{"7", "abcdef012345", "-L 8080:h:80"} {
		if !strings.Contains(got, want) {
			t.Errorf("kill result line missing %q:\n%s", want, got)
		}
	}
}

// TestForwardsSnapshotMsg_CmdresultOnlyWhenRequested guards the ToCmdresult
// discriminator: the text table (cli.PortForwardInfoLines — a banner + header
// + one line per forward) must land in cmdresult only for the `forward ls`
// cmdline dispatch, never for the `f` key or a kill-triggered modal refresh —
// cmdresult is a 200-line ring that evicts oldest-first, so an unconditional
// dump could evict an earlier notice the operator still needs. Errors must
// still surface on both paths.
func TestForwardsSnapshotMsg_CmdresultOnlyWhenRequested(t *testing.T) {
	var fi protocol.PortForwardInfo
	fi.ForwardId = 1
	fi.SetBindAddr([]byte("127.0.0.1"))
	fi.SetTargetHost([]byte("svc"))

	a := New(Config{})
	m, _ := a.Update(ForwardsSnapshotMsg{Forwards: []protocol.PortForwardInfo{fi}, ToCmdresult: false})
	a = m.(*App)
	if strings.Contains(strings.Join(a.cmdresult.lines, "\n"), "PORT FORWARDS") {
		t.Fatal("ToCmdresult=false (f key / modal refresh) must not dump the text table into cmdresult")
	}

	m, _ = a.Update(ForwardsSnapshotMsg{Forwards: []protocol.PortForwardInfo{fi}, ToCmdresult: true})
	a = m.(*App)
	if !strings.Contains(strings.Join(a.cmdresult.lines, "\n"), "PORT FORWARDS") {
		t.Fatal("ToCmdresult=true (forward ls) should dump the text table into cmdresult")
	}
}

// TestForwardsSnapshotMsg_ErrorSurfacesRegardlessOfToCmdresult guards that
// the error path is NOT gated by ToCmdresult — only the success-path text
// dump is conditional.
func TestForwardsSnapshotMsg_ErrorSurfacesRegardlessOfToCmdresult(t *testing.T) {
	boom := errors.New("boom")
	for _, toCmdresult := range []bool{false, true} {
		a := New(Config{})
		m, _ := a.Update(ForwardsSnapshotMsg{Err: boom, ToCmdresult: toCmdresult})
		a = m.(*App)
		if !strings.Contains(strings.Join(a.cmdresult.lines, "\n"), boom.Error()) {
			t.Errorf("ToCmdresult=%v: error should still surface in cmdresult", toCmdresult)
		}
	}
}

// The forwards pane reports traffic, and reports it as zero rather than blank
// for a forward that has carried nothing: 0 is a measurement, absence is not.
func TestForwardsModalShowsTrafficIncludingZero(t *testing.T) {
	var fi protocol.PortForwardInfo
	fi.ForwardId = 7
	fi.SetBindAddr([]byte("127.0.0.1"))
	fi.BindPort = 8080
	fi.SetTargetHost([]byte("localhost"))
	fi.TargetPort = 3000
	fi.SetOriginCid([]byte("ws:abc"))

	m := NewForwardsModal()
	m.Open()
	m.SetSize(220, 24)
	m.ApplySnapshot([]protocol.PortForwardInfo{fi})
	view := m.View()
	for _, want := range []string{"0/0", "taps"} {
		if !strings.Contains(view, want) {
			t.Fatalf("forwards pane hides a zero measurement (%q):\n%s", want, view)
		}
	}
}

// bubbles' renderRow indexes row[i] per COLUMN, so a moment holding N columns
// against N-1-cell rows panics. Resizing must also leave the selection alone.
func TestForwardsModalResizeKeepsRowsAndCursor(t *testing.T) {
	var fs []protocol.PortForwardInfo
	for i := 0; i < 3; i++ {
		var fi protocol.PortForwardInfo
		fi.ForwardId = uint64(i + 1)
		fi.SetBindAddr([]byte("127.0.0.1"))
		fi.SetTargetHost([]byte("localhost"))
		fi.SetOriginCid([]byte("ws:abc"))
		fs = append(fs, fi)
	}
	m := NewForwardsModal()
	m.Open()
	m.SetSize(220, 24)
	m.ApplySnapshot(fs)
	m.table.SetCursor(2)
	for _, w := range []int{60, 220, 40, 120} {
		m.SetSize(w, 24)
		_ = m.View() // must not panic
	}
	if got := m.table.Cursor(); got != 2 {
		t.Fatalf("resize moved the selection to %d", got)
	}
}

// An open pane keeps up with the stream: stats upsert the row, closed removes
// it. Before this the pane showed whatever the fetch on open returned, so a
// forward carrying traffic still read 0/0.
func TestForwardsModalApplyEventKeepsRowsFresh(t *testing.T) {
	var fi protocol.PortForwardInfo
	fi.ForwardId = 7
	fi.SetBindAddr([]byte("127.0.0.1"))
	fi.SetTargetHost([]byte("localhost"))
	fi.SetOriginCid([]byte("ws:abc"))

	m := NewForwardsModal()
	m.Open()
	m.SetSize(220, 24)
	m.ApplySnapshot([]protocol.PortForwardInfo{fi})

	moved := fi
	moved.BytesToTarget = 4096
	moved.ConnsOpen = 2
	moved.ConnsTotal = 3
	m.ApplyEvent(protocol.ForwardStatusEvent{Kind: protocol.StatusEventKind_ForwardStats, Info: moved})

	view := m.View()
	if !strings.Contains(view, "4.0kB") || !strings.Contains(view, "2/3") {
		t.Fatalf("stats event did not reach the row:\n%s", view)
	}

	m.ApplyEvent(protocol.ForwardStatusEvent{Kind: protocol.StatusEventKind_ForwardClosed, Info: moved})
	if got, _ := m.SelectedID(); got != 0 {
		t.Fatalf("closed event left the row behind (selected %d)", got)
	}
}

// A registered event for a forward the pane has never seen inserts it, so a
// forward created while the pane is open appears without a refetch.
func TestForwardsModalApplyEventInsertsAndKeepsTheCursor(t *testing.T) {
	mk := func(id uint64) protocol.PortForwardInfo {
		var fi protocol.PortForwardInfo
		fi.ForwardId = id
		fi.SetBindAddr([]byte("127.0.0.1"))
		fi.SetTargetHost([]byte("localhost"))
		fi.SetOriginCid([]byte("ws:abc"))
		return fi
	}
	m := NewForwardsModal()
	m.Open()
	m.SetSize(220, 24)
	m.ApplySnapshot([]protocol.PortForwardInfo{mk(1), mk(2), mk(3)})
	m.table.SetCursor(2) // forward 3

	// A new forward sorts in ABOVE the cursor; the selection must stay on 3
	// rather than sliding onto another row the next `x` would kill.
	m.ApplyEvent(protocol.ForwardStatusEvent{Kind: protocol.StatusEventKind_ForwardRegistered, Info: mk(0)})
	if got, ok := m.SelectedID(); !ok || got != 3 {
		t.Fatalf("selection moved to %d after an insert above it", got)
	}
	if len(m.forwards) != 4 {
		t.Fatalf("insert did not happen: %d rows", len(m.forwards))
	}
}

// Ctrl+G puts the runner's end on the runner's host (forward --host): the spec
// the modal hands on carries it, the way a workspace line does, and each open
// starts from the task's own place.
func TestPortForwardModal_HostToggle(t *testing.T) {
	a := New(Config{})
	press := func(msg tea.KeyMsg) { a.inPortForwardModal(msg) }
	for _, dir := range []ForwardDirection{ForwardLocal, ForwardRemote} {
		a.openForwardModal("t", dir)
		press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3000/udp")})
		if got := a.portForwardModal.Spec(); got != "3000/udp" {
			t.Fatalf("%v: spec %q", dir, got)
		}
		bit := map[ForwardDirection]string{ForwardLocal: "forward_local_host", ForwardRemote: "forward_remote_host"}[dir]
		if v := a.portForwardModal.View(); !strings.Contains(v, "[ ] on the runner's host") || !strings.Contains(v, bit) {
			t.Fatalf("%v: the form does not show the place:\n%s", dir, v)
		}
		press(tea.KeyMsg{Type: tea.KeyCtrlG})
		if got := a.portForwardModal.Spec(); got != "3000/udp --host" {
			t.Fatalf("%v: spec %q", dir, got)
		}
		if v := a.portForwardModal.View(); !strings.Contains(v, "[x] on the runner's host") {
			t.Fatalf("%v: the form does not show the choice:\n%s", dir, v)
		}
		k, ok := sessionIdentity(&PortForwardSession{Direction: dir, Spec: a.portForwardModal.Spec()})
		if !ok || !k.Host {
			t.Fatalf("%v: session identity %+v %v", dir, k, ok)
		}
		a.portForwardModal.Close()
	}
	a.openForwardModal("t", ForwardLocal)
	if a.portForwardModal.host {
		t.Fatal("the place outlived the modal it was chosen in")
	}
	a.openForwardModal("t", ForwardLink)
	press(tea.KeyMsg{Type: tea.KeyCtrlG})
	if a.portForwardModal.host || strings.Contains(a.portForwardModal.View(), "on the runner's host") {
		t.Fatal("an ip link offers a place")
	}
}

// Ctrl+R steps the route; the spec carries it as a workspace line does, and so
// does the running forward's identity.
func TestPortForwardModal_Route(t *testing.T) {
	a := New(Config{})
	a.openForwardModal("t", ForwardLocal)
	a.inPortForwardModal(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3000")})
	for _, want := range []string{"3000 --route forwarded", "3000 --route direct", "3000"} {
		a.inPortForwardModal(tea.KeyMsg{Type: tea.KeyCtrlR})
		if got := a.portForwardModal.Spec(); got != want {
			t.Fatalf("spec %q, want %q\n%s", got, want, a.portForwardModal.View())
		}
	}
	a.openForwardModal("t", ForwardLink)
	a.inPortForwardModal(tea.KeyMsg{Type: tea.KeyCtrlR})
	if got := a.portForwardModal.Spec(); got != "" {
		t.Fatalf("an empty line became %q", got)
	}
	a.inPortForwardModal(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("10.200.0.1/30 10.200.0.2")})
	if got := a.portForwardModal.Spec(); got != "10.200.0.1/30 10.200.0.2 --route forwarded" || !strings.Contains(a.portForwardModal.View(), "route: forwarded") {
		t.Fatalf("an ip link's line: %q\n%s", got, a.portForwardModal.View())
	}
}

// A forward the server does not carry shows no zeros, and the line under the
// table names the selected one's route at the narrowest usual width.
func TestForwardsModalSaysTheRoute(t *testing.T) {
	m := NewForwardsModal()
	m.SetSize(120, 40)
	m.Open()
	for _, route := range []protocol.DataPlaneRoute{protocol.DataPlaneRoute_Splice, protocol.DataPlaneRoute_Direct} {
		fi := protocol.PortForwardInfo{ForwardId: 1, Route: route}
		m.ApplySnapshot([]protocol.PortForwardInfo{fi})
		if v := m.View(); !strings.Contains(v, "route="+route.String()) {
			t.Fatalf("%v is not named:\n%s", route, v)
		}
		row := portForwardInfoRow(&fi, "")
		if got := row[forwardColIndex(t, "conns")]; (got == "0/0") != (route == protocol.DataPlaneRoute_Splice) {
			t.Fatalf("%v: conns cell %q", route, got)
		}
	}
}

func TestPortForwardInfoRowShowsThePlace(t *testing.T) {
	m := NewForwardsModal()
	col := -1
	for i, c := range m.baseCols {
		if c.Title == "place" {
			col = i
		}
	}
	fi := protocol.PortForwardInfo{ForwardId: 1}
	for _, want := range []string{"task", "host"} {
		fi.SetHost(want == "host")
		row := portForwardInfoRow(&fi, "")
		if len(row) != len(m.baseCols) || row[col] != want {
			t.Fatalf("row %q (column %d), want %q", row, col, want)
		}
	}
}

// "kept" has to survive the widths a terminal really has: the column that says
// a forward comes back is of no use as "k…".
func TestForwardsModalKeptFitsASqueezedPane(t *testing.T) {
	for _, w := range []int{150, 200} {
		m := NewForwardsModal()
		m.SetSize(w, 40)
		if got := m.table.Columns()[forwardColIndex(t, "ws")].Width; got < len("kept") {
			t.Errorf("at %d columns ws is %d cells", w, got)
		}
		if got := m.table.Columns()[forwardColIndex(t, "place")].Width; got < len("task") {
			t.Errorf("at %d columns place is %d cells", w, got)
		}
	}
}

package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// TestRenderNotifyEvent_WorkerShowsTaskIDAndCorrectTime guards two display
// fixes: the worker block's short task id is shown, and ev.Ts is rendered as
// unix seconds (not nanoseconds — the earlier time.Unix(0, ev.Ts) bug rendered
// every event near the epoch).
func TestRenderNotifyEvent_WorkerShowsTaskIDAndCorrectTime(t *testing.T) {
	const taskID = "0f0d4dd6b7d3b64354cf4ff249b87403"
	var ts int64 = 1717800000 // unix seconds
	ev := protocol.NotifyEvent{
		Ts:       uint64(ts),
		Level:    protocol.NotifyLevel_Info,
		Origin:   protocol.NotifyOrigin_Worker,
		TitleLen: 1,
		Title:    []byte("t"),
		TextLen:  2,
		Text:     []byte("hi"),
	}
	ev.SetWorker(protocol.WorkerInfo{
		TaskIdLen:   uint16(len(taskID)),
		TaskId:      []byte(taskID),
		HostnameLen: uint16(len("host1")),
		Hostname:    []byte("host1"),
	})
	got := renderNotifyEvent(ev)

	if !strings.Contains(got, taskID) {
		t.Fatalf("render missing full task id %q: %q", taskID, got)
	}
	if !strings.Contains(got, "host1") {
		t.Fatalf("render missing hostname: %q", got)
	}
	wantTime := time.Unix(ts, 0).Local().Format("15:04:05")
	if !strings.Contains(got, wantTime) {
		t.Fatalf("ts not rendered as unix seconds: got %q, want time %q", got, wantTime)
	}
}

// TestRenderNotifyEvent_NoTitleNoDanglingSeparator: an untitled event shows the
// text cleanly, with no dangling "— " separator (the old format rendered
// "[info]  — text" which read as malformed).
func TestRenderNotifyEvent_NoTitleNoDanglingSeparator(t *testing.T) {
	ev := protocol.NotifyEvent{
		Ts:      1717800000,
		Level:   protocol.NotifyLevel_Info,
		Origin:  protocol.NotifyOrigin_External,
		TextLen: uint16(len("body only")),
		Text:    []byte("body only"),
	}
	got := renderNotifyEvent(ev)
	if !strings.Contains(got, "body only") {
		t.Fatalf("render missing text: %q", got)
	}
	if strings.Contains(got, "— body only") {
		t.Fatalf("untitled event has a dangling separator: %q", got)
	}
}

// Notification text is task-written (and the topic can be fed by any
// subscriber); the pane writes it straight to the terminal, so it strips
// control characters itself.
func TestRenderNotifyEvent_StripsControls(t *testing.T) {
	ev := protocol.NotifyEvent{Ts: 1, Level: protocol.NotifyLevel_Info, Origin: protocol.NotifyOrigin_External}
	ev.SetTitle([]byte("t\x1b[2J"))
	ev.SetText([]byte("x\u009by"))
	if got := renderNotifyEvent(ev); strings.ContainsAny(got, "\x1b\u009b") {
		t.Fatalf("rendered %q, want no ESC/C1", got)
	}
}

func idEvent(epoch, seq uint64, text string) protocol.NotifyEvent {
	ev := protocol.NotifyEvent{Ts: 1, Level: protocol.NotifyLevel_Info, Origin: protocol.NotifyOrigin_External, ServerEpoch: epoch, Seq: seq}
	ev.SetText([]byte(text))
	return ev
}

// L11: a replay after a reconnect adds only what was missed.
func TestNotifyDedupReplayKeepsMissed(t *testing.T) {
	m := NewNotify()
	for seq := uint64(1); seq <= 3; seq++ {
		m.Append(idEvent(7, seq, "x"))
	}
	for seq := uint64(1); seq <= 5; seq++ {
		m.Append(idEvent(7, seq, "x"))
	}
	if n := len(m.events); n != 5 {
		t.Fatalf("%d entries after a replay, want 5", n)
	}
}

func TestNotifyDedupNewEpochShown(t *testing.T) {
	m := NewNotify()
	for seq := uint64(1); seq <= 3; seq++ {
		m.Append(idEvent(7, seq, "x"))
	}
	if !m.Append(idEvent(8, 1, "after restart")) || len(m.events) != 4 {
		t.Fatalf("an event of a new epoch was dropped: %d entries", len(m.events))
	}
}

func TestNotifyIdenticalTextsBothShown(t *testing.T) {
	m := NewNotify()
	m.Append(idEvent(7, 1, "same"))
	m.Append(idEvent(7, 2, "same"))
	if len(m.events) != 2 {
		t.Fatalf("%d entries, want both identical notifications", len(m.events))
	}
}

func TestNotifySelectionStaysOnItsEntry(t *testing.T) {
	m := NewNotify()
	m.Focus()
	for seq := uint64(1); seq <= 3; seq++ {
		m.Append(idEvent(7, seq, "x"))
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if ev, ok := m.Selected(); !ok || ev.Seq != 2 {
		t.Fatalf("after ↑ the selection is seq %d (%v), want 2", ev.Seq, ok)
	}
	m.Append(idEvent(7, 4, "new"))
	if ev, _ := m.Selected(); ev.Seq != 2 {
		t.Fatalf("a new event moved the selection to seq %d", ev.Seq)
	}
}

func TestNotifyPopupKeepsLineBreaks(t *testing.T) {
	body := renderNotifyDetail(idEvent(7, 1, "a\nb\x07c"))
	if !strings.Contains(body, "a\nbc") {
		t.Fatalf("detail = %q, want the text's lines kept and controls stripped", body)
	}
	a := New(Config{})
	a.width, a.height = 120, 40
	a.notify.Append(idEvent(7, 1, "line one\nline two"))
	a.setFocus(focusNotify)
	a = press(t, a, tea.KeyMsg{Type: tea.KeyEnter})
	if !a.detail.IsOpen() || !strings.Contains(a.detail.View(), "line two") {
		t.Fatalf("enter did not open the notification whole")
	}
	a = press(t, a, tea.KeyMsg{Type: tea.KeyEsc})
	if a.detail.IsOpen() {
		t.Fatal("esc did not close it")
	}
}

// A selection moved up (to read one in the popup) must not pin the pane once
// focus leaves it: an unfocused pane shows no selection, so it follows the
// feed again, or new notifications land below the viewport unseen.
func TestNotifyUnfocusedPaneShowsNewArrivals(t *testing.T) {
	m := NewNotify()
	m.SetSize(80, 3)
	for seq := uint64(1); seq <= 6; seq++ {
		m.Append(idEvent(7, seq, "ev"))
	}
	m.Focus()
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m.Blur()
	m.Append(idEvent(7, 7, "NEWEST"))
	if !strings.Contains(m.vp.View(), "NEWEST") {
		t.Fatalf("an unfocused pane hid the newest notification:\n%s", m.vp.View())
	}
}

// The pane is one line an event, but a text's lines must not run together.
func TestRenderNotifyEvent_SeparatesTextLines(t *testing.T) {
	got := renderNotifyEvent(idEvent(7, 1, "first\nsecond"))
	if strings.Contains(got, "firstsecond") || !strings.Contains(got, "first") || strings.Contains(got, "\n") {
		t.Fatalf("pane line = %q, want the two lines on one line, apart", got)
	}
}

// Two identical lines must be told apart: one notification shown twice, or
// two the server recorded. The seq says which.
func TestRenderNotifyEvent_ShowsSeq(t *testing.T) {
	if got := renderNotifyEvent(idEvent(7, 12, "x")); !strings.Contains(got, "#12") {
		t.Fatalf("pane line = %q, want #12", got)
	}
	if got := renderNotifyDetail(idEvent(7, 12, "x")); !strings.Contains(got, "id:    7#12") {
		t.Fatalf("popup = %q, want id: 7#12", got)
	}
}

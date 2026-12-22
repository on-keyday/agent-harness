package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Agent transcripts in the d popup (pillar B): listed under the records, with
// the agent, the session id, both times and the size, and the note naming a
// store that could not be read.
func TestDetailShowsTranscriptsWithAgentTimeAndSize(t *testing.T) {
	a := bgTaskApp(t, protocol.TaskStatus_Detached, protocol.RunMode_Background)
	a.focus = focusTasks
	id := a.tasks.SelectedID()
	if _, ok := a.onDetail(keyRune('d')); !ok || !a.detail.IsOpen() {
		t.Fatal("d did not open the detail popup")
	}
	if !strings.Contains(a.detail.body, "transcripts:") {
		t.Fatalf("the popup does not say transcripts are coming:\n%s", a.detail.body)
	}
	var s protocol.TranscriptSession
	s.SetAgent([]byte("claude"))
	s.SetId([]byte("0f3c2a1e-sess"))
	s.CreatedNs = uint64(time.Date(2026, 11, 14, 9, 0, 0, 0, time.Local).UnixNano())
	s.UpdatedNs = uint64(time.Date(2026, 11, 14, 10, 30, 0, 0, time.Local).UnixNano())
	s.Size = 3 << 20
	s.SetSizeKnown(true)
	m, _ := a.Update(RecordListMsg{TaskID: id})
	a = m.(*App)
	m, _ = a.Update(TranscriptListMsg{TaskID: id, Sessions: []protocol.TranscriptSession{s}, Note: "unavailable: agy: not built"})
	a = m.(*App)
	body := a.detail.body
	for _, want := range []string{"claude", "0f3c2a1e-sess", "2026-11-14 09:00:00", "2026-11-14 10:30:00", "3.0MiB", "agy: not built"} {
		if !strings.Contains(body, want) {
			t.Fatalf("transcripts block lacks %q:\n%s", want, body)
		}
	}
	if r, tr := strings.Index(body, "records:"), strings.Index(body, "transcripts:"); r < 0 || tr < r {
		t.Fatalf("records must stay, above transcripts:\n%s", body)
	}
	// A late record list does not erase the transcripts, and vice versa.
	m, _ = a.Update(RecordListMsg{TaskID: id})
	if !strings.Contains(m.(*App).detail.body, "0f3c2a1e-sess") {
		t.Fatal("a record list replaced the transcripts block")
	}
}

func TestDetailTranscriptListError(t *testing.T) {
	a := bgTaskApp(t, protocol.TaskStatus_Detached, protocol.RunMode_Background)
	a.focus = focusTasks
	id := a.tasks.SelectedID()
	a.onDetail(keyRune('d'))
	m, _ := a.Update(TranscriptListMsg{TaskID: id, Err: errors.New("runner_offline: boom")})
	a = m.(*App)
	if !strings.Contains(a.detail.body, "transcripts:") || !strings.Contains(a.detail.body, "boom") {
		t.Fatalf("a failed transcript list is not shown:\n%s", a.detail.body)
	}
	// An answer for a task the popup no longer shows is dropped.
	m, _ = a.Update(TranscriptListMsg{TaskID: strings.Repeat("cd", 16), Err: errors.New("other task")})
	if strings.Contains(m.(*App).detail.body, "other task") {
		t.Fatal("another task's answer reached the popup")
	}
	// With nothing recorded the block says none, never a blank.
	m, _ = a.Update(TranscriptListMsg{TaskID: id})
	if !strings.Contains(m.(*App).detail.body, "transcripts:   none") {
		t.Fatalf("an empty list is not shown as none:\n%s", m.(*App).detail.body)
	}
}

// d does not ask the runner for transcripts: listing one runs each agent's
// own lister there (opencode through its CLI, for up to a minute). The popup
// names the key, and s in the popup asks.
func TestDetailListsTranscriptsOnlyOnS(t *testing.T) {
	a := bgTaskApp(t, protocol.TaskStatus_Detached, protocol.RunMode_Background)
	a.focus = focusTasks
	a.client = &cli.Client{} // non-nil is enough; the returned cmds are never run
	a.onDetail(keyRune('d'))
	if body := a.detail.body; strings.Contains(body, "transcripts:   loading") || !strings.Contains(body, "transcripts:   s: list") {
		t.Fatalf("d asked for transcripts, or the popup does not name s:\n%s", body)
	}
	if !strings.Contains(a.detail.View(), "s: transcripts") {
		t.Fatalf("the footer does not offer s:\n%s", a.detail.View())
	}
	m, cmd := a.Update(keyRune('s'))
	a = m.(*App)
	if cmd == nil || !strings.Contains(a.detail.body, "transcripts:   loading…") {
		t.Fatalf("s did not ask (cmd %v):\n%s", cmd != nil, a.detail.body)
	}
	if !a.detail.IsOpen() {
		t.Fatal("s closed the popup")
	}
}

// A transcript's bytes written into the results pane would draw into the TUI.
func TestTuiTranscriptGetNeedsOutputFile(t *testing.T) {
	a := New(Config{})
	if cmd := (tuiVerbs{a}).TranscriptGet(verb.TranscriptGetAction{TaskID: strings.Repeat("ab", 16), Session: "s"}); cmd != nil {
		t.Fatal("transcript get with no -o ran")
	}
	if !strings.Contains(strings.Join(a.cmdresult.lines, "\n"), "-o") {
		t.Fatalf("no explanation naming -o: %v", a.cmdresult.lines)
	}
}

// The d popup shows the task's last assistant text under the prompt, in the
// prompt's shape, with when it was fetched; it is asked for when the popup
// opens (the app holds no client here, so the popup says so instead).
func TestDetailShowsTheLastMessageUnderThePrompt(t *testing.T) {
	a := bgTaskApp(t, protocol.TaskStatus_Detached, protocol.RunMode_Background)
	a.focus = focusTasks
	id := a.tasks.SelectedID()
	if _, ok := a.onDetail(keyRune('d')); !ok || !a.detail.IsOpen() {
		t.Fatal("d did not open the detail popup")
	}
	if !strings.Contains(a.detail.body, "last message:") {
		t.Fatalf("no last-message line on open:\n%s", a.detail.body)
	}
	at := time.Date(2026, 12, 14, 21, 0, 5, 0, time.Local)
	m, _ := a.Update(LastMessageMsg{TaskID: id, Message: cli.LastMessage{Text: "DONE: all green\nsecond line", Session: "s1", At: at}})
	a = m.(*App)
	body := a.detail.body
	want := "last message (fetched 21:00:05):\nDONE: all green\nsecond line"
	if !strings.Contains(body, want) {
		t.Fatalf("popup lacks %q:\n%s", want, body)
	}
	if strings.Index(body, "last message (") < strings.Index(body, "prompt:") || strings.Index(body, "last message (") > strings.Index(body, "records:") {
		t.Fatalf("the last message is not between the prompt and the records:\n%s", body)
	}
	// Another task's answer arriving late does not land in this popup.
	m, _ = a.Update(LastMessageMsg{TaskID: "other", Message: cli.LastMessage{Text: "WRONG", At: at}})
	if strings.Contains(m.(*App).detail.body, "WRONG") {
		t.Fatal("another task's last message was shown")
	}
	m, _ = a.Update(LastMessageMsg{TaskID: id, Err: errors.New("transcript get --last: runner_unsupported")})
	if !strings.Contains(m.(*App).detail.body, "last message:  (transcript get --last: runner_unsupported)") {
		t.Fatalf("the error is not shown:\n%s", m.(*App).detail.body)
	}
}

// The d popup shows where the task's time went after the last message, read
// when the popup opens (no client here, so it says so), and only for the
// task it shows.
func TestDetailShowsTheTimingAfterTheLastMessage(t *testing.T) {
	a := bgTaskApp(t, protocol.TaskStatus_Detached, protocol.RunMode_Background)
	a.focus = focusTasks
	id := a.tasks.SelectedID()
	if _, ok := a.onDetail(keyRune('d')); !ok || !a.detail.IsOpen() {
		t.Fatal("d did not open the detail popup")
	}
	if !strings.Contains(a.detail.body, "time spent:    (not connected)") {
		t.Fatalf("no timing line on open:\n%s", a.detail.body)
	}
	at := time.Date(2026, 12, 19, 1, 0, 5, 0, time.Local)
	m, _ := a.Update(LastMessageMsg{TaskID: id, Message: cli.LastMessage{Text: "DONE", Session: "s1", At: at}})
	m, _ = m.(*App).Update(TimingMsg{TaskID: id, Timing: cli.TimingText{Text: "session claude s1\n  tool 34.0s", At: at}})
	a = m.(*App)
	body := a.detail.body
	want := "time spent (fetched 01:00:05, transcript time):\nsession claude s1\n  tool 34.0s"
	if !strings.Contains(body, want) {
		t.Fatalf("popup lacks %q:\n%s", want, body)
	}
	if strings.Index(body, "time spent (") < strings.Index(body, "last message (") || strings.Index(body, "time spent (") > strings.Index(body, "records:") {
		t.Fatalf("the timing is not between the last message and the records:\n%s", body)
	}
	m, _ = a.Update(TimingMsg{TaskID: "other", Timing: cli.TimingText{Text: "WRONG", At: at}})
	if strings.Contains(m.(*App).detail.body, "WRONG") {
		t.Fatal("another task's timing was shown")
	}
	m, _ = a.Update(TimingMsg{TaskID: id, Err: errors.New("transcript time: runner_unsupported")})
	if !strings.Contains(m.(*App).detail.body, "time spent:    (transcript time: runner_unsupported)") {
		t.Fatalf("the error is not shown:\n%s", m.(*App).detail.body)
	}
}

// The d popup shows the tokens the task used between its last message and
// its timing, for the task it shows only.
func TestDetailShowsTheTokens(t *testing.T) {
	a := bgTaskApp(t, protocol.TaskStatus_Detached, protocol.RunMode_Background)
	a.focus = focusTasks
	id := a.tasks.SelectedID()
	if _, ok := a.onDetail(keyRune('d')); !ok || !strings.Contains(a.detail.body, "tokens:        (not connected)") {
		t.Fatalf("no tokens line on open:\n%s", a.detail.body)
	}
	at := time.Date(2026, 12, 23, 1, 0, 5, 0, time.Local)
	m, _ := a.Update(UsageMsg{TaskID: id, Usage: cli.UsageText{Text: "1 session\n  total 3", At: at}})
	body := m.(*App).detail.body
	i := strings.Index(body, "tokens (fetched 01:00:05, transcript usage):\n1 session\n  total 3")
	if i < 0 || i < strings.Index(body, "last message:") || i > strings.Index(body, "time spent:") {
		t.Fatalf("tokens not between the last message and the timing:\n%s", body)
	}
	m, _ = m.(*App).Update(UsageMsg{TaskID: "other", Usage: cli.UsageText{Text: "WRONG", At: at}})
	if strings.Contains(m.(*App).detail.body, "WRONG") {
		t.Fatal("another task's tokens were shown")
	}
	m, _ = m.(*App).Update(UsageMsg{TaskID: id, Err: errors.New("transcript usage: runner_unsupported")})
	if !strings.Contains(m.(*App).detail.body, "tokens:        (transcript usage: runner_unsupported)") {
		t.Fatalf("the error is not shown:\n%s", m.(*App).detail.body)
	}
}

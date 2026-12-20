package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestHostLogModalScrollAndKeys(t *testing.T) {
	m := NewHostLogModal()
	m.SetSize(80, 18) // bodyHeight = 8
	m.OpenLoading("server", "", cli.HostLogOpts{})
	if !m.IsOpen() {
		t.Fatal("expected modal open after OpenLoading")
	}
	if !strings.Contains(m.View(), "Fetching process log") {
		t.Fatalf("loading view missing prompt: %q", m.View())
	}

	var lines []string
	for i := 1; i <= 20; i++ {
		lines = append(lines, "line "+string(rune('A'+i-1)))
	}
	raw := strings.Join(lines, "\n") + "\n"
	m.SetResult(HostLogResultMsg{
		Target: "server",
		Opts:   cli.HostLogOpts{},
		Snap: cli.HostLogSnapshot{
			Source:      protocol.HostLogSource_Ring,
			TotalSize:   uint64(len(raw)),
			StartOffset: 0,
			Data:        []byte(raw),
		},
	})
	// Tail read starts scrolled to bottom.
	if m.scroll == 0 {
		t.Fatal("expected tail read to start scrolled to bottom")
	}
	if !strings.Contains(m.View(), "line T") {
		t.Fatalf("tail view should show newest line: %q", m.View())
	}

	m.ScrollTop()
	if m.scroll != 0 || !strings.Contains(m.View(), "line A") {
		t.Fatalf("ScrollTop failed: scroll=%d view=%q", m.scroll, m.View())
	}
	m.ScrollBy(3)
	if m.scroll != 3 {
		t.Fatalf("ScrollBy(3) = %d, want 3", m.scroll)
	}
	m.ScrollBottom()
	if m.scroll != m.maxScroll() {
		t.Fatalf("ScrollBottom = %d, want %d", m.scroll, m.maxScroll())
	}

	// Range read starts at top.
	m.SetResult(HostLogResultMsg{
		Target: "server",
		Opts:   cli.HostLogOpts{HasOffset: true, Offset: 0},
		Snap: cli.HostLogSnapshot{
			Source:      protocol.HostLogSource_File,
			TotalSize:   uint64(len(raw)),
			StartOffset: 0,
			Data:        []byte(raw),
		},
	})
	if m.scroll != 0 {
		t.Fatalf("range read scroll = %d, want 0", m.scroll)
	}

	// Error display.
	m.SetResult(HostLogResultMsg{Target: "server", Err: errors.New("permission denied")})
	if !strings.Contains(m.View(), "permission denied") {
		t.Fatalf("error view missing message: %q", m.View())
	}

	// App overlay key dispatch closes on Esc.
	a := &App{hostLogModal: m}
	a.inHostLogModal(tea.KeyMsg{Type: tea.KeyEsc})
	if a.hostLogModal.IsOpen() {
		t.Fatal("Esc should close hostLogModal")
	}
}

// `o` prepends the part of the log before the view: the tail starts at a line
// boundary, the older bytes join the cut line, the line in view stays in view,
// and an answer for a view that moved on is dropped.
func TestHostLogModalReadsOlder(t *testing.T) {
	m := NewHostLogModal()
	m.SetSize(80, 18) // bodyHeight = 8
	m.OpenLoading("runner aabbccdd", "aabbccdd", cli.HostLogOpts{})
	var tail strings.Builder
	tail.WriteString("ut-line\n") // the cut end of a line: dropped from the tail
	for i := 0; i < 12; i++ {
		tail.WriteString("new " + string(rune('a'+i)) + "\n")
	}
	m.SetResult(HostLogResultMsg{Target: "runner aabbccdd", RunnerID: "aabbccdd", Snap: cli.HostLogSnapshot{
		Source: protocol.HostLogSource_File, TotalSize: 5000, StartOffset: 4000, Data: []byte(tail.String()),
	}})
	if m.start != 4008 || m.lines[0] != "new a" {
		t.Fatalf("tail: start=%d first=%q", m.start, m.lines[0])
	}
	if !m.CanReadOlder() || !strings.Contains(m.View(), "o reads 64 KiB older") {
		t.Fatalf("tail view should offer older: %q", m.View())
	}
	m.ScrollTop()
	before := m.StartOlder()
	if before != 4008 || m.CanReadOlder() {
		t.Fatalf("StartOlder = %d, in flight %v", before, m.older)
	}
	// An answer for another view (another runner, an earlier start) is dropped.
	m.SetOlder(HostLogOlderMsg{RunnerID: "other", Asked: before, Snap: cli.HostLogSnapshot{StartOffset: 3000, Data: []byte("x\n")}})
	m.SetOlder(HostLogOlderMsg{RunnerID: "aabbccdd", Asked: 1, Snap: cli.HostLogSnapshot{StartOffset: 3000, Data: []byte("x\n")}})
	if m.start != 4008 {
		t.Fatalf("a stale answer moved the view to %d", m.start)
	}
	m.SetOlder(HostLogOlderMsg{RunnerID: "aabbccdd", Asked: before, Oldest: true, Snap: cli.HostLogSnapshot{
		StartOffset: 0, Data: []byte("old 1\nold 2\n"),
	}})
	if m.start != 0 || m.lines[0] != "old 1" || m.lines[2] != "new a" {
		t.Fatalf("after older: start=%d lines=%q", m.start, m.lines[:3])
	}
	if m.scroll != 2 {
		t.Fatalf("the line in view should stay: scroll=%d, want 2", m.scroll)
	}
	if m.CanReadOlder() || !strings.Contains(m.View(), "the start of the log") {
		t.Fatalf("at byte 0 nothing older: %q", m.View())
	}
	// `o` without a client does nothing.
	a := &App{hostLogModal: m}
	if cmd := a.inHostLogModal(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")}); cmd != nil {
		t.Fatal("o with no client should not read")
	}
}

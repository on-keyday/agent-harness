package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// h turns low-bandwidth mode on and off; while on, every attach this TUI makes
// asks for the screen without the ring's history, and the header says so.
func TestLowBandwidthKeyToggles(t *testing.T) {
	a := New(Config{})
	m0, _ := a.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	a = m0.(*App)
	if !strings.Contains(a.View(), "harness-tui") {
		t.Fatalf("no header to read: %q", a.View())
	}
	if strings.Contains(a.View(), "low-bw") {
		t.Fatalf("the header says low-bw while it is off")
	}
	if a.replayFor(0) != cli.FullReplay {
		t.Fatalf("off by default: replayFor(0) = %+v", a.replayFor(0))
	}
	m, _ := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	a = m.(*App)
	if got := a.replayFor(0); got != cli.ReplayFor(true, 0) {
		t.Fatalf("after h: replayFor(0) = %+v", got)
	}
	if got := a.replayFor(cli.GridPaneReplayLimit); got != cli.ReplayFor(true, cli.GridPaneReplayLimit) {
		t.Fatalf("after h: a pane's replay = %+v", got)
	}
	if !strings.Contains(a.View(), "low-bw") {
		t.Fatalf("the header does not say low-bw is on")
	}
	m, _ = a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	a = m.(*App)
	if a.replayFor(0) != cli.FullReplay {
		t.Fatalf("h again: replayFor(0) = %+v", a.replayFor(0))
	}
	if strings.Contains(a.View(), "low-bw") {
		t.Fatalf("the header still says low-bw after turning it off")
	}
}

func TestLowBandwidthFlagStartsOn(t *testing.T) {
	a := New(Config{LowBandwidth: true})
	if got := a.replayFor(0); got.Mode != protocol.AttachReplay_Screen {
		t.Fatalf("replayFor(0) = %+v, want screen", got)
	}
}

// A pane captures the replay when the grid opens: toggling afterwards changes
// the next grid, not the panes already streaming (no reattach storm).
func TestLowBandwidthReadAtAttachTime(t *testing.T) {
	a := New(Config{LowBandwidth: true})
	p := NewPaneStreamer("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 24, 80)
	if p.replay != cli.ReplayFor(false, cli.GridPaneReplayLimit) {
		t.Fatalf("a pane's default replay = %+v, want the 128 KiB tail", p.replay)
	}
	p.replay = a.replayFor(cli.GridPaneReplayLimit)
	m, _ := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	a = m.(*App)
	if p.replay != cli.ReplayFor(true, cli.GridPaneReplayLimit) {
		t.Fatalf("toggling changed a running pane's replay: %+v", p.replay)
	}
	if a.replayFor(0) != cli.FullReplay {
		t.Fatalf("the toggle did not take: %+v", a.replayFor(0))
	}
}

// The TUI-hosted ssh gateway reads the setting at each attach.
func TestLowBandwidthReachesTheSSHGateway(t *testing.T) {
	a := New(Config{})
	f := a.lowBandwidthNow
	if f() {
		t.Fatal("off by default")
	}
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if !f() {
		t.Fatal("the gateway's func does not see the toggle")
	}
}

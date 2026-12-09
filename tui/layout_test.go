package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// TestViewHeightFitsTerminal verifies that View() fills the terminal exactly,
// from the 24-row minimum layout() accepts upward: more rows overflow it, fewer
// leave rows the tables could have used. The panels other than the runners +
// tasks row are fixed (16 rows, see layout), so the tables absorb the rest.
func TestViewHeightFitsTerminal(t *testing.T) {
	heights := []int{24, 30, 35, 40, 50}
	for _, h := range heights {
		t.Run(fmt.Sprintf("height=%d", h), func(t *testing.T) {
			a := New(Config{Server: "ws://test:8080", DefaultRepo: ""})
			a.width = 120
			a.height = h
			a.layout()

			view := a.View()
			got := lipgloss.Height(view)
			if got > h {
				t.Errorf("View() height = %d, want <= %d (overflows terminal by %d row(s))",
					got, h, got-h)
			}
			if got < h {
				t.Errorf("View() height = %d at a %d-row terminal: %d row(s) left unused", got, h, h-got)
			}
		})
	}
}

// TestTaskTableTakesFreedRows: the task log pane is gone (A3, A-D30), and the
// rows it held go to the task table, which used to be fixed at 10.
func TestTaskTableTakesFreedRows(t *testing.T) {
	a := New(Config{Server: "ws://test:8080", DefaultRepo: ""})
	a.width, a.height = 120, 40
	a.layout()
	if got := a.tasks.table.Height(); got <= 10 {
		t.Fatalf("task table shows %d rows at a 40-row terminal, want more than 10", got)
	}
}

// Every screen keeps the header row, so the caps-request count is in sight
// inside a modal or an overlay too (caps-request spec D13), and the screen
// still fits the terminal: the overlay is sized one row shorter for it.
func TestOverlaysKeepTheHeaderRow(t *testing.T) {
	opens := map[string]func(a *App){
		"overview":      func(a *App) { a.overview.Open(); a.overview.SetSize(a.width, a.overlayHeight()); a.rebuildOverview() },
		"caps requests": func(a *App) { a.onCapsRequests(keyMsg("J")) },
		"conns":         func(a *App) { a.connsModal.SetSize(a.width, a.overlayHeight()); a.connsModal.Open() },
		"board":         func(a *App) { a.boardModal.SetSize(a.width, a.overlayHeight()); a.boardModal.Open() },
		"execs":         func(a *App) { a.execsModal.SetSize(a.width, a.overlayHeight()); a.execsModal.Open() },
		"idle watchers": func(a *App) { a.idleWatchersModal.SetSize(a.width, a.overlayHeight()); a.idleWatchersModal.Open() },
	}
	for _, size := range [][2]int{{80, 24}, {160, 50}} {
		for name, open := range opens {
			t.Run(fmt.Sprintf("%s/%dx%d", name, size[0], size[1]), func(t *testing.T) {
				a := New(Config{Server: "ws://test:8080"})
				a.width, a.height = size[0], size[1]
				a.layout()
				open(a)
				view := a.View()
				first, _, _ := strings.Cut(view, "\n")
				if !strings.Contains(first, "caps-req") {
					t.Errorf("first row has no caps-req count: %q", first)
				}
				if got := lipgloss.Height(view); got > a.height {
					t.Errorf("screen is %d rows on a %d-row terminal", got, a.height)
				}
			})
		}
	}
}

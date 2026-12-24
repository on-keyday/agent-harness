package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// recPane records whether the grid has it attached, and the stagger it was
// last started with.
type recPane struct {
	*PaneStreamer
	on    bool
	delay time.Duration
	t     *testing.T
}

func (p *recPane) Start(_ context.Context, _ *cli.Client, d time.Duration) {
	if p.on {
		p.t.Errorf("%s started twice", p.TaskID())
	}
	p.on, p.delay = true, d
}
func (p *recPane) Suspend() { p.on = false }
func (p *recPane) Stop()    { p.on = false }

func windowGrid(t *testing.T, n int) GridModel {
	m := NewGridModel()
	for i := 0; i < n; i++ {
		m.panes = append(m.panes, &recPane{PaneStreamer: NewPaneStreamer(fmt.Sprintf("%08d", i), 24, 80), t: t})
	}
	m.open, m.client, m.ctx = true, &cli.Client{}, context.Background()
	m.attached = map[gridPane]bool{}
	m.SetSize(120, 40)
	m.syncAttached()
	return m
}

// checkWindow: the page on screen is attached, and no more than the bound is.
func checkWindow(t *testing.T, m GridModel, when string) {
	t.Helper()
	on := 0
	for i, p := range m.panes {
		if p.(*recPane).on {
			on++
		} else if i >= m.pageStart() && i < m.pageEnd() {
			t.Errorf("%s: pane %d is on screen (page %d) but not attached", when, i, m.page)
		}
	}
	if want := min(len(m.panes), gridMaxAttached); on != want {
		t.Errorf("%s: %d attached, want %d", when, on, want)
	}
}

func TestGridEverySessionReachable(t *testing.T) {
	m := windowGrid(t, 32)
	checkWindow(t, m, "open")
	if m.pageCount() != 6 {
		t.Fatalf("32 panes: %d pages, want 6", m.pageCount())
	}
	if !strings.Contains(m.View(), "32 sessions") {
		t.Error("the bar does not count every session")
	}
	for _, key := range []string{"]", "["} {
		for i := 0; i < 5; i++ {
			m, _ = m.Update(keyMsg(key))
			checkWindow(t, m, key)
		}
	}
	for i := 0; i < 31; i++ {
		m, _ = m.Update(keyMsg("l"))
		checkWindow(t, m, "l")
	}
	if m.FocusedTaskID() != "00000031" {
		t.Fatalf("l stops at %s, want the last session", m.FocusedTaskID())
	}
	for i := 0; i < 31; i++ {
		m, _ = m.Update(keyMsg("H"))
		checkWindow(t, m, "H")
	}
	for len(m.panes) > 0 {
		m, _ = m.Update(keyMsg("x"))
		checkWindow(t, m, "x")
	}
}

func TestGridAttachesThePageOnScreenFirst(t *testing.T) {
	m := windowGrid(t, 60)
	m.setPage(9) // far from page 0: nothing in the new window is attached yet
	for i := m.pageStart(); i < m.pageEnd(); i++ {
		if d := m.panes[i].(*recPane).delay; d >= gridPerPage*gridStagger {
			t.Errorf("pane %d on screen starts after %v", i, d)
		}
	}
}

// Open must list sessions past the attach bound. The canceled ctx keeps the
// panes from dialing.
func TestGridOpenKeepsSessionsPastTheBound(t *testing.T) {
	var tasks []protocol.TaskInfo
	for i := 0; i < 30; i++ {
		ti := protocol.TaskInfo{Kind: protocol.TaskKind_Interactive, Status: protocol.TaskStatus_Detached}
		ti.Id.Id[0] = byte(i + 1)
		tasks = append(tasks, ti)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := NewGridModel()
	m.Open(ctx, &cli.Client{}, tasks, "all", false)
	defer m.Close()
	if len(m.panes) != 30 || len(m.attached) != gridMaxAttached {
		t.Fatalf("panes=%d attached=%d, want 30 and %d", len(m.panes), len(m.attached), gridMaxAttached)
	}
}

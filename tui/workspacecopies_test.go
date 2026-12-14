package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/on-keyday/agent-harness/cli"
)

const copiesSample = "[workspace dev]\nserver-rev  = 3\n\n[workspace dev task " + wsTaskA + "]\nresume = continue\n\n[workspace local-only]\n"

// The screen merges the file's workspaces with the server's copies by name,
// one row each, and a batched key burst ("jx") is read per rune.
func TestWorkspaceCopiesMergeAndKeys(t *testing.T) {
	a, _ := newWorkspaceApp(t, copiesSample)
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	a.workspaceCopies.now = func() time.Time { return at.Add(5 * time.Minute) }
	a.width, a.height = 200, 50
	a.onWorkspaceCopies(WorkspaceCopiesMsg{File: a.workspaceFile, Rows: []cli.WorkspaceCopyRow{
		{Name: "dev", Rev: 4, TaskCount: 2, UpdatedAt: at},
		{Name: "server-only", Rev: 1, TaskCount: 0, UpdatedAt: at},
	}})
	m := &a.workspaceCopies
	if !m.IsOpen() || len(m.rows) != 3 {
		t.Fatalf("rows: %+v", m.rows)
	}
	view := m.View()
	for _, want := range []string{
		"dev          local: 1 task(s), server-rev 3  |  server: rev 4, 2 task(s), updated",
		"local-only   local: 0 task(s), never pushed or pulled  |  server: -",
		"server-only  local: -  |  server: rev 1, 0 task(s)",
		"by operator",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	// "jx" in ONE message: move to local-only, then x on a row with no
	// server copy, which is refused on the status line, not armed.
	a.inWorkspaceCopies(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("jx")})
	if r, _ := m.Selected(); r.Name != "local-only" || m.rmArmed != "" || !m.statusErr ||
		!strings.Contains(m.View(), "the selected row has no server copy") {
		t.Fatalf("after jx: row %q armed %q status %q\n%s", r.Name, m.rmArmed, m.status, m.View())
	}
	// One x on a row with a copy arms; any other key disarms.
	a.inWorkspaceCopies(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("jx")})
	if m.rmArmed != "server-only" || !strings.Contains(m.View(), "x again removes the server copy of server-only") {
		t.Fatalf("armed %q", m.rmArmed)
	}
	a.inWorkspaceCopies(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	if m.rmArmed != "" {
		t.Fatalf("k left %q armed", m.rmArmed)
	}
	// A refresh keeps the cursor on its row.
	a.onWorkspaceCopies(WorkspaceCopiesMsg{File: a.workspaceFile, Rows: []cli.WorkspaceCopyRow{{Name: "dev", Rev: 4, UpdatedAt: at}}})
	if r, _ := m.Selected(); r.Name != "local-only" {
		t.Errorf("refresh moved the cursor to %q", r.Name)
	}
}

// A verb's outcome lands on the status line while the screen covers the
// results pane: the error line when it failed, the last output line otherwise.
func TestWorkspaceCopiesStatus(t *testing.T) {
	var m WorkspaceCopiesModal
	m.SetStatus("workspace push dev: rev 5 (1 task(s))", "", nil)
	if m.status != "workspace push dev: rev 5 (1 task(s))" || m.statusErr {
		t.Errorf("ok status %q %v", m.status, m.statusErr)
	}
	m.SetStatus("", "workspace push dev: refused — x", errors.New("e"))
	if m.status != "workspace push dev: refused — x" || !m.statusErr {
		t.Errorf("error status %q %v", m.status, m.statusErr)
	}
}

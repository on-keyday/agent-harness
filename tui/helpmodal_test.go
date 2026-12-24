package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func helpApp(w, h int) *App {
	a := New(Config{Server: "ws://test:8080"})
	a.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return a
}

func helpKey(a *App, k tea.KeyType) { a.Update(tea.KeyMsg{Type: k}) }

// typeKeys sends s one key at a time.
func helpType(a *App, s string) {
	for _, r := range s {
		a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func selectedName(t *testing.T, a *App) string {
	t.Helper()
	r, ok := a.help.Selected()
	if !ok {
		t.Fatalf("no row is selected (filter %q)", a.help.filter.Value())
	}
	return r.name
}

// `?` lists only keys that do something in the focused pane, its own first.
func TestHelpHereListsTheFocusedPanesKeys(t *testing.T) {
	a := helpApp(120, 40)
	a.setFocus(focusRunners)
	helpType(a, "?")
	if !a.help.IsOpen() || a.help.view != helpHere {
		t.Fatal("? did not open the help on the pane's keys")
	}
	rows := a.help.rows(helpHere)
	if rows[0].where != "runners" || rows[len(rows)-1].where != "any pane" {
		t.Errorf("order = %q … %q, want the pane's keys then the global ones", rows[0].where, rows[len(rows)-1].where)
	}
	for _, r := range rows {
		if r.label == "cancel" {
			t.Error("the runners pane's help lists the tasks-only cancel key")
		}
	}
	found := false
	for _, r := range a.help.rows(helpAllKeys) {
		found = found || r.label == "cancel"
	}
	if !found {
		t.Error("the list of every key has no cancel")
	}
}

// Every size the TUI runs at, every list, every row: the window is exactly
// inside the terminal and the selected row is on it. CJK terminals draw the
// ambiguous-width glyphs wide, so the width is measured that way too.
func TestHelpFitsTheTerminal(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {120, 40}, {200, 60}} {
		a := helpApp(sz[0], sz[1])
		helpType(a, "?")
		for v := helpView(0); v < helpViewCount; v++ {
			for i := range a.help.rows(v) {
				a.help.cursor = i
				a.help.SetSize(sz[0], a.overlayHeight())
				view := a.help.View()
				if h := lipgloss.Height(view); h > a.overlayHeight() {
					t.Fatalf("%v view %d row %d: %d rows, room for %d", sz, v, i, h, a.overlayHeight())
				}
				if w := lipgloss.Width(view); w > sz[0] {
					t.Fatalf("%v view %d row %d: %d cells wide", sz, v, i, w)
				}
				if i < a.help.top || i >= a.help.top+a.help.listRows() {
					t.Fatalf("%v view %d: row %d is selected and scrolled out", sz, v, i)
				}
			}
			helpKey(a, tea.KeyTab)
		}
		if a.help.view != helpHere {
			t.Error("tab did not come back round to the first list")
		}
	}
}

// Letters filter instead of running their main-view action, q included.
func TestHelpFilterTakesEveryLetter(t *testing.T) {
	a := helpApp(120, 40)
	helpType(a, "?")
	helpType(a, "requests")
	if a.capsRequests.IsOpen() || a.filepicker.IsOpen() || !a.help.IsOpen() {
		t.Fatal("a letter typed into the filter reached the main view")
	}
	if got := selectedName(t, a); got != mainKeys.CapsRequests {
		t.Errorf("filter \"requests\" selects %q, want %q", got, mainKeys.CapsRequests)
	}
	helpKey(a, tea.KeyEsc)
	if !a.help.IsOpen() || a.help.filter.Value() != "" {
		t.Error("the first Esc should clear the filter and keep the window")
	}
	helpKey(a, tea.KeyEsc)
	if a.help.IsOpen() {
		t.Error("Esc with no filter should close the window")
	}
}

// A single letter is in nearly every description; the row whose key it is has
// to come first, in the case typed.
func TestHelpFilterPutsTheExactKeyFirst(t *testing.T) {
	for _, tc := range []struct{ filter, label string }{{"G", "git"}, {"g", "grid"}, {"up", "select"}} {
		if got := matchRows(allKeyHelpRows(), tc.filter)[0].label; got != tc.label {
			t.Errorf("filter %q puts %q first, want %q", tc.filter, got, tc.label)
		}
	}
	for _, r := range commandHelpRows() {
		if got := matchRows(commandHelpRows(), r.name)[0].name; got != r.name {
			t.Errorf("`help %s` selects %q", r.name, got)
		}
	}
	if got := matchRows(allKeyHelpRows(), "zzz-none"); len(got) != 0 {
		t.Errorf("a filter matching nothing kept %d rows", len(got))
	}
}

// `help <words>` typed on the command line opens the command list filtered,
// Enter opens the verb's flags, and Esc walks back.
func TestHelpCommandOpensTheCommandList(t *testing.T) {
	a := helpApp(120, 40)
	a.setFocus(focusCmdline)
	a.cmdline.SetValue("help session new")
	helpKey(a, tea.KeyEnter)
	if !a.help.IsOpen() || a.help.view != helpCommands {
		t.Fatalf("help did not open the command list; results: %v", a.cmdresult.lines)
	}
	if got := selectedName(t, a); got != "session new" {
		t.Fatalf("`help session new` selects %q", got)
	}
	helpKey(a, tea.KeyEnter)
	if !a.detail.IsOpen() || !strings.Contains(a.detail.body, "--deadline") {
		t.Fatal("enter did not open the command's flags")
	}
	// Drawn over the list, as it takes the keys over it.
	if v := a.View(); !strings.Contains(v, "flags:") && !strings.Contains(v, "session new [") {
		t.Errorf("the flags are not what is drawn:\n%s", v)
	}
	helpKey(a, tea.KeyEsc)
	if a.detail.IsOpen() || !a.help.IsOpen() {
		t.Error("esc should return to the list")
	}
}

// Bare `help` lists everything.
func TestBareHelpListsEveryCommand(t *testing.T) {
	a := helpApp(120, 40)
	a.setFocus(focusCmdline)
	a.cmdline.SetValue("help")
	helpKey(a, tea.KeyEnter)
	if n := len(a.help.rows(helpCommands)); !a.help.IsOpen() || n != len(commandHelpRows()) {
		t.Errorf("open=%v rows=%d, want all %d", a.help.IsOpen(), n, len(commandHelpRows()))
	}
}

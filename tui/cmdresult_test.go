package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// panelRows are the rows the panel shows now, without the padding. Tests render no
// colour unless they write it themselves.
func panelRows(m CmdResultModel) []string {
	rows := strings.Split(m.View(), "\n")
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return rows
}

// unspaced drops the white space, which is all that folding may change: a break
// falls at a space, after a hyphen, or inside a word longer than the row.
func unspaced(s string) string { return strings.Join(strings.Fields(s), "") }

// refusal is what the server answers a task that widens conditions it could
// not grant, built by the type that words it.
func refusal() error {
	cond := func(name string) *authority.Condition {
		return &authority.Condition{Kind: protocol.ConditionKind_AgentSet, Agents: []string{name}}
	}
	return errors.New((&authority.WidenedError{Changes: []authority.KeptChange{
		{Caps: protocol.Capability_Resume, Was: cond("bash"), Now: cond("claude")},
		{Caps: protocol.Capability_TranscriptRead, Was: cond("codex"), Now: nil},
	}}).Error())
}

// A caps set refusal names the capability and its condition past column 80.
// On an 80x24 terminal all of it is reached with the keys that scroll
// the focused panel, through the App, so a key the main screen takes first
// would fail here.
func TestCapsSetRefusalIsReadableAt80Columns(t *testing.T) {
	a := oneTableApp(80, 24)
	err := refusal()
	id := strings.Repeat("ab", 16)
	a.Update(SetCapsResultMsg{Opts: cli.SetCapsOpts{TaskID: id}, Err: err})
	want := unspaced("caps set failed: " + err.Error())
	if lipgloss.Width(want) < 2*80 {
		t.Fatalf("the refusal is too short to test with: %q", want)
	}
	// Lines after it push it up, so that reading it takes scrolling.
	for i := 0; i < 5; i++ {
		a.cmdresult.Append(fmt.Sprintf("later %d", i))
	}
	if strings.Contains(strings.Join(panelRows(a.cmdresult), " "), "caps set failed") {
		t.Fatal("the refusal needs no scrolling: the test shows nothing")
	}

	a.setFocus(focusCmdresult)
	press(t, a, runes("b"), runes("b"), runes("b"), runes("b"))
	if !a.cmdresult.vp.AtTop() {
		t.Fatalf("b does not reach the top: offset %d", a.cmdresult.vp.YOffset)
	}
	got := []string{}
	for {
		got = append(got, panelRows(a.cmdresult)[0])
		before := a.cmdresult.vp.YOffset
		press(t, a, runes("j"))
		if a.cmdresult.vp.YOffset == before {
			got = append(got, panelRows(a.cmdresult)[1:]...)
			break
		}
	}
	if all := unspaced(strings.Join(got, "")); !strings.Contains(all, want) {
		t.Errorf("the refusal is not whole:\n got %s\nwant %s", all, want)
	}
	if h, w := lipgloss.Height(a.View()), lipgloss.Width(a.View()); h != 24 || w > 80 {
		t.Errorf("the screen is %dx%d, want 80x24", w, h)
	}
}

// A coloured line stays coloured on every row it folds into, each row closing
// what it opened: the row above may be scrolled away, and the border is next.
func TestCmdResultFoldKeepsTheColour(t *testing.T) {
	const red, reset = "\x1b[38;5;196m", "\x1b[0m"
	m := NewCmdResult()
	m.SetSize(30, 5)
	m.Append(red + strings.TrimSpace(strings.Repeat("refused ", 12)) + reset + " plain")
	rows := strings.Split(m.View(), "\n")
	coloured := 0
	for _, r := range rows {
		if !strings.Contains(r, "refused") {
			continue
		}
		coloured++
		open, text := strings.Index(r, "38;5;196"), strings.Index(r, "refused")
		if open < 0 || open > text {
			t.Errorf("row not coloured: %q", r)
		}
		if end := max(strings.LastIndex(r, reset), strings.LastIndex(r, "\x1b[m")); end < strings.LastIndex(r, "refused") {
			t.Errorf("row leaves its colour open: %q", r)
		}
	}
	if coloured < 3 {
		t.Fatalf("%d rows, want the line folded into several:\n%q", coloured, rows)
	}
}

func TestCmdResultFold(t *testing.T) {
	long := strings.Repeat("x", 25)
	for _, tc := range []struct {
		name, line string
		want       []string
	}{
		{"exactly the width", "0123456789", []string{"0123456789"}},
		{"at a space", "0123 56789 abc", []string{"0123 56789", "abc"}},
		{"no space", long, []string{long[:10], long[:10], long[:5]}},
		{"wide runes", "あいうえおか", []string{"あいうえお", "か"}},
		{"own newline", "a\nb", []string{"a", "b"}},
		{"tab", "a\tb", []string{"a    b"}},
		{"empty", "", []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewCmdResult()
			m.SetSize(10, len(tc.want))
			m.Append(tc.line)
			if got := panelRows(m); strings.Join(got, "|") != strings.Join(tc.want, "|") || m.vp.TotalLineCount() != len(tc.want) {
				t.Errorf("got %q of %d rows, want %q", got, m.vp.TotalLineCount(), tc.want)
			}
		})
	}
}

// The help block is laid out for the panel's width already: folding it again
// changes no row that fits. Its synopsis is the one line that may not.
func TestHelpBlockIsNotFoldedTwice(t *testing.T) {
	a := oneTableApp(80, 24)
	a.focus = focusCmdline
	a.cmdline.SetValue("caps set -h")
	press(t, a, enter)
	_, err := ParseCommand("caps set -h", "")
	var help *verb.HelpRequested
	if !errors.As(err, &help) {
		t.Fatalf("no help: %v", err)
	}
	lines := help.Lines(a.cmdresult.Width())
	fit, wrapped := 0, 0
	for i, l := range lines {
		if lipgloss.Width(l) > a.cmdresult.Width() {
			continue
		}
		fit++
		if strings.HasPrefix(l, "        ") {
			wrapped++
		}
		if got := strings.TrimRight(a.cmdresult.folded[i+1], " "); got != strings.TrimRight(l, " ") { // [0] is the input
			t.Errorf("row changed:\n got %q\nwant %q", got, l)
		}
	}
	if fit < 5 || wrapped == 0 {
		t.Fatalf("%d rows fit, %d of them continuations: the block tests nothing:\n%s", fit, wrapped, strings.Join(lines, "\n"))
	}
}

func numbered(m *CmdResultModel, n int) {
	for i := 0; i < n; i++ {
		m.Append(fmt.Sprintf("line %03d %s", i, strings.TrimSpace(strings.Repeat("word ", 20))))
	}
}

func TestCmdResultResize(t *testing.T) {
	t.Run("at the end stays at the end", func(t *testing.T) {
		m := NewCmdResult()
		m.SetSize(118, 5)
		numbered(&m, 20)
		for _, w := range []int{78, 40, 118} {
			m.SetSize(w, 5)
			if !m.vp.AtBottom() || m.vp.PastBottom() {
				t.Errorf("width %d: offset %d of %d rows", w, m.vp.YOffset, m.vp.TotalLineCount())
			}
			// The last line has 20 words; one cut at the edge shows fewer.
			if _, last, _ := strings.Cut(strings.Join(panelRows(m), " "), "line 019"); strings.Count(last, "word") != 20 {
				t.Errorf("width %d: the last line is cut:\n%s", w, m.View())
			}
		}
	})
	t.Run("scrolled up keeps its line", func(t *testing.T) {
		m := NewCmdResult()
		m.SetSize(118, 5)
		numbered(&m, 20)
		m.vp.SetYOffset(7)
		for _, w := range []int{78, 40, 118} {
			m.SetSize(w, 5)
			if got := panelRows(m)[0]; !strings.HasPrefix(got, "line 007") {
				t.Errorf("width %d: the top row is %q", w, got)
			}
		}
	})
	t.Run("inside a line stays inside it", func(t *testing.T) {
		m := NewCmdResult()
		m.SetSize(40, 5)
		numbered(&m, 20)
		rows := lipgloss.Height(m.folded[0])
		m.vp.SetYOffset(7*rows + rows - 1)
		m.SetSize(30, 5)
		if line, row, _ := m.topLine(); line != 7 || row == 0 {
			t.Errorf("the top row is row %d of line %d, want a later row of line 7", row, line)
		}
	})
	t.Run("many resizes do not drift", func(t *testing.T) {
		m := NewCmdResult()
		m.SetSize(78, 5)
		m.Append(strings.TrimSpace(strings.Repeat("word ", 120)))
		numbered(&m, 20)
		m.vp.SetYOffset(5)
		for i := 0; i < 20; i++ {
			m.SetSize(98, 5)
			m.SetSize(78, 5)
		}
		if line, row, _ := m.topLine(); line != 0 || row != 5 {
			t.Errorf("the top row is row %d of line %d, want row 5 of line 0", row, line)
		}
	})
	t.Run("nothing appended", func(t *testing.T) {
		m := NewCmdResult()
		m.SetSize(40, 5)
		if got := panelRows(m)[0]; got != "(no command yet)" {
			t.Errorf("the placeholder is gone: %q", got)
		}
		m.Append("x")
		m.Clear()
		m.SetSize(60, 5)
		if got := strings.TrimSpace(strings.Join(panelRows(m), "")); got != "" {
			t.Errorf("a resize after Clear shows %q", got)
		}
	})
}

// The cap counts appended lines: folding must not evict sooner.
func TestCmdResultCapCountsLinesNotRows(t *testing.T) {
	m := NewCmdResult()
	m.SetSize(40, 5)
	numbered(&m, cmdResultMax+1)
	if len(m.lines) != cmdResultMax || len(m.folded) != cmdResultMax || m.vp.TotalLineCount() <= cmdResultMax {
		t.Fatalf("%d lines, %d folded, %d rows", len(m.lines), len(m.folded), m.vp.TotalLineCount())
	}
	m.vp.GotoTop()
	if got := panelRows(m)[0]; !strings.HasPrefix(got, "line 001") {
		t.Errorf("the oldest kept line is %q, want line 001", got)
	}
	// A resize after an eviction folds the lines that are left.
	m.SetSize(200, 5)
	if got := panelRows(m)[0]; !strings.HasPrefix(got, "line 001") || m.vp.TotalLineCount() != cmdResultMax {
		t.Errorf("after a resize: %q of %d rows", got, m.vp.TotalLineCount())
	}
}

// Log lines that arrive while the operator reads further up leave the rows where
// they are, evictions included; otherwise the panel shows what arrived.
func TestCmdResultLogWhileReading(t *testing.T) {
	for _, tc := range []struct {
		name            string
		focused, scroll bool
		held            bool
	}{
		{"focused, scrolled up", true, true, true},
		{"focused, at the end", true, false, false},
		{"not focused, scrolled up", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewCmdResult()
			m.SetSize(40, 5)
			numbered(&m, cmdResultMax)
			if tc.focused {
				m.Focus()
			}
			if tc.scroll {
				m.vp.SetYOffset(50*lipgloss.Height(m.folded[0]) + 1)
			}
			before := m.View()
			m.AppendLog("[log] one")
			m.AppendLog("[log] two")
			if held := m.View() == before; held != tc.held {
				t.Errorf("held=%v, want %v:\n%s", held, tc.held, m.View())
			}
			if !tc.held && !strings.Contains(m.View(), "[log] two") {
				t.Errorf("the new line is not shown:\n%s", m.View())
			}
		})
	}
	t.Run("the rows read are evicted", func(t *testing.T) {
		m := NewCmdResult()
		m.SetSize(40, 5)
		numbered(&m, cmdResultMax)
		m.Focus()
		m.vp.GotoTop()
		m.AppendLog("[log] one")
		if got := panelRows(m)[0]; !strings.HasPrefix(got, "line 001") {
			t.Errorf("the top row is %q, want the oldest line left", got)
		}
	})
}

// Only log records wait: through the App, a record leaves the rows being read,
// and a key pressed there shows its answer.
func TestKeyAnswerIsShownWhileReading(t *testing.T) {
	a := oneTableApp(80, 24)
	numbered(&a.cmdresult, 20)
	a.setFocus(focusCmdresult)
	press(t, a, runes("b"))
	before := a.cmdresult.View()
	a.Update(LogTailMsg{Line: "a record"})
	if a.cmdresult.View() != before {
		t.Errorf("a log record moved the rows:\n%s", a.cmdresult.View())
	}
	press(t, a, runes("F"))
	if !strings.Contains(a.cmdresult.View(), "focus the tasks pane first") {
		t.Errorf("the answer to F is not shown:\n%s", a.cmdresult.View())
	}
}

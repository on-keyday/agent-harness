package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// S in the issues modal steps the summary off → 3h → 1h → 1d → off, asks
// for the numbers on every step that shows it, drops a late answer to an
// older step, and draws the three sparklines under the list.
func TestIssueStatsPanelSteps(t *testing.T) {
	a := issuesApp(t, issueFixRow(1, "open one", protocol.IssueState_Open, protocol.IssueCloseReason_None))
	a.client = &cli.Client{}
	if v := a.View(); strings.Contains(v, "Stats") {
		t.Fatalf("the panel shows before S:\n%s", v)
	}
	m, cmd := a.Update(runes("S"))
	a = m.(*App)
	if cmd == nil || !a.issueStats.IsOpen() || a.issueStats.Bucket() != verb.IssueStatsBucket3h {
		t.Fatalf("S: open=%v bucket=%v cmd=%v, want 3h and a request", a.issueStats.IsOpen(), a.issueStats.Bucket(), cmd != nil)
	}
	if v := a.View(); !strings.Contains(v, "Stats") || !strings.Contains(v, "loading") || !strings.Contains(v, "S next: 1h") {
		t.Errorf("before the answer:\n%s", v)
	}
	now := time.Now()
	rows := []protocol.IssueStatsRow{{CreatedAt: uint64(now.Add(-time.Hour).UnixNano())}, {CreatedAt: uint64(now.Add(-2 * time.Hour).UnixNano()), ClosedAt: uint64(now.UnixNano())}}
	st := cli.ComputeIssueStats(rows, verb.IssueStatsAction{Bucket: verb.IssueStatsBucket3h}, now)
	a.Update(IssueStatsMsg{Seq: a.issueStats.seq - 1, Stats: cli.IssueStats{}, At: now}) // an older request's answer
	if a.issueStats.loaded {
		t.Fatal("an answer to an older request was taken")
	}
	a.Update(IssueStatsMsg{Seq: a.issueStats.seq, Stats: st, At: now})
	v := a.View()
	for _, want := range []string{"bucket 3h", "24 buckets", "2 issues", "filed ", "closed ", "open ", "1 now", "max "} {
		if !strings.Contains(v, want) {
			t.Errorf("the panel lacks %q:\n%s", want, v)
		}
	}
	if !strings.Contains(v, "▁") {
		t.Errorf("no sparkline drawn:\n%s", v)
	}
	// The list re-reads on every issue event; the panel follows it.
	seq := a.issueStats.seq
	if _, cmd := a.Update(IssueListMsg{Rows: []protocol.IssueRow{issueFixRow(1, "open one", protocol.IssueState_Open, protocol.IssueCloseReason_None)}}); cmd == nil || a.issueStats.seq != seq+1 {
		t.Errorf("a list answer did not re-count: seq %d → %d", seq, a.issueStats.seq)
	}
	for _, want := range []verb.IssueStatsBucket{verb.IssueStatsBucket1h, verb.IssueStatsBucket1d} {
		a = press(t, a, runes("S"))
		if a.issueStats.Bucket() != want || a.issueStats.loaded {
			t.Errorf("S: bucket %v loaded %v, want %v and a fresh load", a.issueStats.Bucket(), a.issueStats.loaded, want)
		}
	}
	a = press(t, a, runes("S"))
	if a.issueStats.IsOpen() || strings.Contains(a.View(), "Stats") {
		t.Error("the fourth S did not turn the panel off")
	}
	if !strings.Contains(a.issues.ModalView(""), "S stats") {
		t.Error("the modal's key line does not name S")
	}
}

// At 80x24, the smallest size harness-tui runs at, the modal and the panel
// fit the overlay together (16 + 7 of 23 rows when measured): a taller panel
// or modal would push the modal's heading off the screen.
func TestIssueStatsPanelFitsAnEightyByTwentyFour(t *testing.T) {
	rows := make([]protocol.IssueRow, 40)
	for i := range rows {
		rows[i] = issueFixRow(byte(i+1), "an issue", protocol.IssueState_Open, protocol.IssueCloseReason_None)
	}
	a := issuesApp(t, rows...)
	a.client = &cli.Client{}
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	a = press(t, a, tea.KeyMsg{Type: tea.KeyEsc})
	a = press(t, a, runes("Y"))
	if !a.issues.IsOpen() || a.height != 24 {
		t.Fatalf("modal open %v at height %d", a.issues.IsOpen(), a.height)
	}
	a = press(t, a, runes("S"))
	a.Update(IssueStatsMsg{Seq: a.issueStats.seq, Stats: cli.ComputeIssueStats(nil, verb.IssueStatsAction{}, time.Now()), At: time.Now()})
	box := a.issues.ModalView("")
	panel := a.issueStats.View(lipgloss.Width(box))
	if got := lipgloss.Height(box) + lipgloss.Height(panel); got > a.overlayHeight() {
		t.Errorf("modal %d + panel %d rows = %d, the overlay has %d", lipgloss.Height(box), lipgloss.Height(panel), got, a.overlayHeight())
	}
}

// An error is shown in the panel, not dropped.
func TestIssueStatsPanelShowsAnError(t *testing.T) {
	a := issuesApp(t)
	a.client = &cli.Client{}
	a = press(t, a, runes("S"))
	a.Update(IssueStatsMsg{Seq: a.issueStats.seq, Err: errTest("permission denied")})
	if v := a.View(); !strings.Contains(v, "issue stats: permission denied") {
		t.Errorf("the error is not shown:\n%s", v)
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }

package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
)

// IssueStatsModel is the issues modal's S summary
// (docs/superpowers/specs/2026-12-09-issue-tracker-design.md, Amendment 10):
// `issue stats` with its default window drawn as three sparklines — filed,
// closed and open per bucket — under the list. S steps it off → 3h → 1h → 1d
// → off, as s steps the state filter. The counting is cli.ComputeIssueStats,
// the function `issue stats` prints from, so the panel and the command line
// cannot count the same issues differently.
type IssueStatsModel struct {
	// step is the place in issueStatsSteps; 0 = off.
	step int
	// seq numbers the requests; an answer for an older one is dropped (S
	// pressed twice before the first answer).
	seq     int
	loaded  bool
	stats   cli.IssueStats
	err     error
	updated time.Time
}

// issueStatsSteps are the buckets S steps through after off.
var issueStatsSteps = []verb.IssueStatsBucket{verb.IssueStatsBucket3h, verb.IssueStatsBucket1h, verb.IssueStatsBucket1d}

func (m *IssueStatsModel) IsOpen() bool { return m.step > 0 }

// Bucket is the bucket shown; meaningful only while open.
func (m *IssueStatsModel) Bucket() verb.IssueStatsBucket {
	if m.step == 0 {
		return issueStatsSteps[0]
	}
	return issueStatsSteps[m.step-1]
}

// Next is the S key. It reports whether the panel is open afterwards.
func (m *IssueStatsModel) Next() bool {
	m.step = (m.step + 1) % (len(issueStatsSteps) + 1)
	m.loaded, m.err = false, nil
	return m.IsOpen()
}

// nextLabel names what S does next, for the panel's heading.
func (m *IssueStatsModel) nextLabel() string {
	if m.step >= len(issueStatsSteps) {
		return "off"
	}
	return issueStatsSteps[m.step].String()
}

// IssueStatsMsg is the answer of DoIssueStats.
type IssueStatsMsg struct {
	Seq   int
	Stats cli.IssueStats
	Err   error
	At    time.Time
}

// DoIssueStats asks for the stats rows through the long-lived client and
// counts them as `issue stats --bucket <b>` does.
func DoIssueStats(c *cli.Client, seq int, b verb.IssueStatsBucket) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rows, err := c.IssueStatsRows(ctx)
		now := time.Now()
		if err != nil {
			return IssueStatsMsg{Seq: seq, Err: err, At: now}
		}
		return IssueStatsMsg{Seq: seq, Stats: cli.ComputeIssueStats(rows, verb.IssueStatsAction{Bucket: b}, now), At: now}
	}
}

// SetAnswer takes an answer; one for an older request is ignored.
func (m *IssueStatsModel) SetAnswer(msg IssueStatsMsg) {
	if msg.Seq != m.seq || !m.IsOpen() {
		return
	}
	m.loaded, m.err, m.updated = true, msg.Err, msg.At
	if msg.Err == nil {
		m.stats = msg.Stats
	}
}

// View is the panel, width cells wide (the modal's box) and at most rows high
// when it can be, or "" while off. The sparklines are always drawn; of the
// figure lines under them as many as fit, and the heading says how many do not.
func (m *IssueStatsModel) View(width, rows int) string {
	if !m.IsOpen() {
		return ""
	}
	head := FocusedStyle.Render("Stats") + "  " + MutedStyle.Render(fmt.Sprintf("bucket %s · S next: %s", m.Bucket(), m.nextLabel()))
	var lines []string
	switch {
	case m.err != nil:
		lines = []string{ErrorStyle.Render("issue stats: " + m.err.Error())}
	case !m.loaded:
		lines = []string{MutedStyle.Render("loading…")}
	default:
		lines = issueStatsLines(m.stats)
		if m.stats.Issues > 0 {
			more := issueStatsFigureLines(m.stats.Figures)
			// The border takes two rows and the heading one.
			fit := min(len(more), max(0, rows-3-len(lines)))
			lines = append(lines, more[:fit]...)
			if left := len(more) - fit; left > 0 {
				head += MutedStyle.Render(fmt.Sprintf(" · %d more in a taller window", left))
			}
		}
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1)
	if width > 2 {
		box = box.Width(width - 2)
	}
	return box.Render(head + "\n" + strings.Join(lines, "\n"))
}

// issueStatsLines are the panel's body: the window, then one sparkline per
// count with the window's total (open: now) and the largest bucket, which is
// the height the full block stands for. Every count is printed, 0 included.
func issueStatsLines(st cli.IssueStats) []string {
	if len(st.Buckets) == 0 {
		return []string{MutedStyle.Render("no buckets")}
	}
	from := st.Buckets[0].Start.Format("01-02 15:04")
	lines := []string{MutedStyle.Render(fmt.Sprintf("%d buckets from %s to now · %d issues", len(st.Buckets), from, st.Issues))}
	row := func(name string, pick func(cli.IssueStatsBucketCount) int, total string) string {
		vals := cli.IssueStatsSeries(st, pick)
		top := 0
		for _, v := range vals {
			top = max(top, v)
		}
		return fmt.Sprintf("%-6s %s  %s · max %d", name, cli.IssueStatsSparkline(vals), total, top)
	}
	lines = append(lines,
		row("filed", func(b cli.IssueStatsBucketCount) int { return b.Filed }, fmt.Sprintf("%d", st.Filed)),
		row("closed", func(b cli.IssueStatsBucketCount) int { return b.Closed }, fmt.Sprintf("%d", st.Closed)),
		row("open", func(b cli.IssueStatsBucketCount) int { return b.Open }, fmt.Sprintf("%d now", st.Open)),
	)
	return lines
}

// issueStatsFigureLines are the main figures, each line narrow enough for the
// panel of an 80-column window, where a wrapped one would push the modal off
// the screen (the rest is in
// `issue stats --json` and the WebUI's 統計 view). A value the record does not
// give reads "unknown".
func issueStatsFigureLines(f cli.IssueStatsFigures) []string {
	pace := fmt.Sprintf("pace   filed %.1f/day · closed %.1f/day · %s", f.Pace.FiledPerDay, f.Pace.ClosedPerDay, f.Pace.Trend)
	if d := f.Pace.DaysToEmpty; d != nil {
		pace += fmt.Sprintf(", empty in %.0fd", *d)
	}
	closedBy := func(d int) string {
		if c, ok := f.Closing.At(d); ok {
			return fmt.Sprintf("%dd %.0f%%", d, c.Closed*100)
		}
		return fmt.Sprintf("%dd unknown", d)
	}
	oldest := ""
	if len(f.Open.Oldest) > 0 {
		oldest = " · oldest " + cli.IssueStatsDuration(&f.Open.Oldest[0].Age)
	}
	reopened := fmt.Sprintf("%d of %d reopened", f.Reopened.Count, f.Reopened.Of)
	if f.Reopened.Of == 0 && f.Reopened.Unknown > 0 {
		reopened = "reopened unknown"
	}
	return []string{
		pace,
		fmt.Sprintf("time   to a decision p50 %s (n %d) · in runs p50 %s (n %d)",
			cli.IssueStatsDuration(f.Decision.P50), f.Decision.N, cli.IssueStatsDuration(f.Run.P50), f.Run.N),
		fmt.Sprintf("closed within %s · %s · %s (n %d)", closedBy(1), closedBy(7), closedBy(21), f.Closing.N),
		fmt.Sprintf("open   median age %s%s · %s", cli.IssueStatsDuration(f.Open.P50), oldest, reopened),
		fmt.Sprintf("landed p50 %s after run (n %d) · %d in it · %d of %d known",
			cli.IssueStatsDuration(f.Landing.P50), f.Landing.N, f.Landing.DuringRun, f.Landing.Known, f.Landing.Of),
	}
}

// --- the App's half ---

// requestIssueStats asks for the panel's numbers; nil while it is off.
func (a *App) requestIssueStats() tea.Cmd {
	if !a.issueStats.IsOpen() || a.client == nil {
		return nil
	}
	a.issueStats.seq++
	return DoIssueStats(a.client, a.issueStats.seq, a.issueStats.Bucket())
}

// issueListMinRows is the least of the list the figure lines may leave.
const issueListMinRows = 10

// fitIssueList gives the panel's figure lines rows of the list, which otherwise
// takes all the screen has, while the panel is on and the list keeps
// issueListMinRows. In a smaller window the list keeps its size and the panel
// says that there is more.
func (a *App) fitIssueList() {
	h := modalTableHeight(a.height)
	if n := len(issueStatsFigureLines(cli.IssueStatsFigures{})); a.issueStats.IsOpen() && h-n >= issueListMinRows {
		h -= n
	}
	a.issues.SetSize(modalTableWidth(a.width), h)
}

// onIssueStatsKey is S in the issues modal: the next bucket, or off.
func (a *App) onIssueStatsKey() tea.Cmd {
	open := a.issueStats.Next()
	a.fitIssueList()
	if !open {
		return nil
	}
	if a.client == nil {
		a.issueStats.SetAnswer(IssueStatsMsg{Seq: a.issueStats.seq, Err: fmt.Errorf("not connected")})
		return nil
	}
	return a.requestIssueStats()
}

// issueStatsRefresh re-counts after the list answered: the list re-reads on
// every issue event and on Y, and the panel follows it.
func (a *App) issueStatsRefresh(msg IssueListMsg) tea.Cmd {
	if msg.Err != nil {
		return nil
	}
	return a.requestIssueStats()
}

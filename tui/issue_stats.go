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

// View is the panel, width cells wide (the modal's box), or "" while off.
func (m *IssueStatsModel) View(width int) string {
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

// --- the App's half ---

// requestIssueStats asks for the panel's numbers; nil while it is off.
func (a *App) requestIssueStats() tea.Cmd {
	if !a.issueStats.IsOpen() || a.client == nil {
		return nil
	}
	a.issueStats.seq++
	return DoIssueStats(a.client, a.issueStats.seq, a.issueStats.Bucket())
}

// onIssueStatsKey is S in the issues modal: the next bucket, or off.
func (a *App) onIssueStatsKey() tea.Cmd {
	if !a.issueStats.Next() {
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

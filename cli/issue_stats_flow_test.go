//go:build !js

package cli_test

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

const (
	hFiled    = protocol.IssueHistoryKind_Filed
	hDecided  = protocol.IssueHistoryKind_Decided
	hStarted  = protocol.IssueHistoryKind_Started
	hEnded    = protocol.IssueHistoryKind_Ended
	hClosed   = protocol.IssueHistoryKind_Closed
	hReopened = protocol.IssueHistoryKind_Reopened
	hLanded   = protocol.IssueHistoryKind_Landed
	hLost     = protocol.IssueHistoryKind_StartLost
)

var flowNow = jstAt(30, 0, 0)

// hoursAgo is a time before flowNow.
func hoursAgo(h float64) time.Time { return flowNow.Add(-time.Duration(h * float64(time.Hour))) }

// flowRow is an issue of key filed `filed` hours before flowNow, with events
// given as kind, hours after filing. A row with a closing event last is closed.
func flowRow(key string, filed float64, events ...any) protocol.IssueStatsRow {
	at := func(h float64) uint64 { return ns(hoursAgo(filed).Add(time.Duration(h * float64(time.Hour)))) }
	r := protocol.IssueStatsRow{CreatedAt: at(0), IssueState: protocol.IssueState_Open}
	r.SetKey([]byte(key))
	ev := []protocol.IssueStatsEvent{{Kind: hFiled, At: at(0)}}
	for n := 0; n < len(events); n += 2 {
		k, h := events[n].(protocol.IssueHistoryKind), events[n+1].(float64)
		ev = append(ev, protocol.IssueStatsEvent{Kind: k, At: at(h)})
		switch k {
		case hEnded:
			r.IssueState, r.ClosedAt, r.CloseReason = protocol.IssueState_Closed, at(h), protocol.IssueCloseReason_TaskSucceeded
		case hClosed:
			r.IssueState, r.ClosedAt, r.CloseReason = protocol.IssueState_Closed, at(h), protocol.IssueCloseReason_Dropped
		case hReopened:
			r.IssueState, r.ClosedAt, r.CloseReason = protocol.IssueState_Open, 0, protocol.IssueCloseReason_None
		case hStarted:
			r.IssueState = protocol.IssueState_Running
		}
	}
	if r.CloseReason == protocol.IssueCloseReason_TaskSucceeded {
		r.SetDecisionPresent(true)
		r.SetDeliver(protocol.IssueDeliver_Commit)
	}
	r.SetEvents(ev)
	return r
}

func verbLanded(t *testing.T, args ...string) verb.IssueLandedAction {
	t.Helper()
	a, err := verb.ParseCmdIssueLanded(verb.CLI, args, nil)
	if err != nil {
		t.Fatalf("issue landed %v: %v", args, err)
	}
	return a
}

// The issue is named once, and what is not an id or a commit is refused here.
func TestIssueLandedGrammar(t *testing.T) {
	id, task := strings.Repeat("a", 32), strings.Repeat("b", 32)
	if a := verbLanded(t, id, "--commit", "0123abcd"); a.ID != id || a.Commit != "0123abcd" || a.Task != "" {
		t.Errorf("by id: %+v", a)
	}
	if a := verbLanded(t, "--task", task); a.Task != task || a.ID != "" {
		t.Errorf("by task: %+v", a)
	}
	for _, bad := range [][]string{{}, {id, "--task", task}, {"--task", "abc"}, {id, "--commit", "HEAD"}, {id, id}} {
		if _, err := verb.ParseCmdIssueLanded(verb.CLI, bad, nil); err == nil {
			t.Errorf("issue landed %v parsed", bad)
		}
	}
}

func flowOf(t *testing.T, rows []protocol.IssueStatsRow, args ...string) cli.IssueStatsFigures {
	t.Helper()
	return cli.ComputeIssueStats(rows, parseStats(t, args...), flowNow).Figures
}

func wantHours(t *testing.T, what string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got/3600-want) > 1e-6 {
		t.Errorf("%s = %s, want %gh", what, cli.IssueStatsDuration(got), want)
	}
}

func wantRatio(t *testing.T, what string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 1e-9 {
		t.Errorf("%s = %v, want %g", what, got, want)
	}
}

// Nothing filed: no figure is 0 where there is nothing to measure.
func TestIssueFiguresOfNothingAreUnknown(t *testing.T) {
	f := flowOf(t, nil)
	for what, v := range map[string]*float64{"decision": f.Decision.P50, "run": f.Run.P50, "run p85": f.Run.P85, "share": f.Share.Run,
		"open age": f.Open.P50, "reopened": f.Reopened.Rate, "landing": f.Landing.P50, "days to empty": f.Pace.DaysToEmpty, "new per close": f.Pace.NewPerClose} {
		if v != nil {
			t.Errorf("%s = %v, want unknown", what, *v)
		}
	}
	if len(f.Closing.Days) != 0 || f.Landing.Of != 0 || f.Pace.Trend != "level" {
		t.Errorf("closing %+v landing %+v trend %q", f.Closing, f.Landing, f.Pace.Trend)
	}
	var out bytes.Buffer
	if err := cli.IssueStatsJSON(&out, cli.ComputeIssueStats(nil, parseStats(t), flowNow)); err != nil {
		t.Fatal(err)
	}
	var j map[string]any
	if err := json.Unmarshal(out.Bytes(), &j); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"pace", "decision_wait", "run", "share", "closing", "open_age", "reopened", "landing_wait", "close_reasons", "kinds", "key_prefixes", "exclude_key_prefixes"} {
		if v, ok := j[k]; !ok || v == nil {
			t.Errorf("--json %s = %v (present %v)", k, v, ok)
		}
	}
	if v, ok := j["landing_wait"].(map[string]any)["p50_seconds"]; !ok || v != nil {
		t.Errorf("--json landing p50 = %v (present %v), want null", v, ok)
	}
}

// Days until empty exist only while more close than are filed.
func TestIssuePaceSaysEmptyingOnlyWhenItIs(t *testing.T) {
	// 24 buckets of 1d on local midnight: the window is the 23 days before now
	// (now is midnight, on the last bucket's start).
	args := []string{"--bucket", "1d"}
	open := flowRow("", 40*24)
	gone := func() protocol.IssueStatsRow { return flowRow("", 40*24, hClosed, 30*24.0) }
	f := flowOf(t, []protocol.IssueStatsRow{open, open, gone(), gone(), flowRow("", 24)}, args...)
	if f.Pace.Trend != "emptying" || math.Abs(f.Pace.Days-23) > 1e-9 {
		t.Fatalf("pace %+v, want emptying over 23 days", f.Pace)
	}
	wantRatio(t, "days to empty", f.Pace.DaysToEmpty, 3/(1.0/23)) // three open, one a window fewer
	wantRatio(t, "new per close", f.Pace.NewPerClose, 0.5)
	f = flowOf(t, []protocol.IssueStatsRow{flowRow("", 24), flowRow("", 24), gone()}, args...)
	if f.Pace.Trend != "growing" || f.Pace.DaysToEmpty != nil {
		t.Errorf("growing: %+v", f.Pace)
	}
	f = flowOf(t, []protocol.IssueStatsRow{flowRow("", 24), gone()}, args...)
	if f.Pace.Trend != "level" || f.Pace.DaysToEmpty != nil {
		t.Errorf("level: %+v", f.Pace)
	}
}

// The wait for a decision counts the undecided as "longer than so far", so it
// is not the decided ones' median.
func TestIssueDecisionWaitCountsTheUndecided(t *testing.T) {
	rows := []protocol.IssueStatsRow{
		flowRow("", 100, hDecided, 1.0, hStarted, 1.0, hEnded, 3.0),
		flowRow("", 100, hDecided, 2.0, hStarted, 2.0, hEnded, 4.0),
		flowRow("", 50),
		flowRow("", 60),
		flowRow("", 90, hClosed, 70.0), // dropped with no decision
	}
	d := flowOf(t, rows).Decision
	if d.N != 5 || d.Decided != 2 || d.Waiting != 2 || d.Undecided != 1 || d.Unknown != 0 {
		t.Errorf("counts %+v", d)
	}
	if d.P50 != nil {
		t.Errorf("p50 = %s: two of five are decided, so half is not reached", cli.IssueStatsDuration(d.P50))
	}
	wantHours(t, "decided only p50", d.DecidedOnly.P50, 1)
	wantHours(t, "decided only p85", d.DecidedOnly.P85, 2)
	trimmed := flowRow("", 100, hDecided, 5.0)
	trimmed.SetHistoryTrimmed(true)
	if d := flowOf(t, append(rows, trimmed)).Decision; d.Unknown != 1 || d.N != 5 {
		t.Errorf("a trimmed history: %+v, want one unknown and still 5 counted", d)
	}
}

// All the runs of an issue are one figure; a second `ended` only replaces a
// reason; what has no pair is unknown.
func TestIssueRunTimeSumsTheRuns(t *testing.T) {
	twice := flowRow("", 100, hDecided, 1.0, hStarted, 1.0, hEnded, 3.0, hReopened, 10.0, hDecided, 12.0, hStarted, 12.0, hEnded, 17.0, hEnded, 30.0)
	// The server's closed_at is the first of the two ends.
	twice.ClosedAt = ns(hoursAgo(83))
	f := flowOf(t, []protocol.IssueStatsRow{twice})
	if f.Run.N != 1 {
		t.Fatalf("run %+v", f.Run)
	}
	wantHours(t, "run", f.Run.P50, 7)
	// Of 17h: open 0-1 and 10-12, runs 1-3 and 12-17, closed 3-10.
	wantRatio(t, "undecided share", f.Share.Undecided, 3.0/17)
	wantRatio(t, "run share", f.Share.Run, 7.0/17)
	wantRatio(t, "other share", f.Share.Other, 7.0/17)
	if f.Reopened.Count != 1 || f.Reopened.Of != 1 {
		t.Errorf("reopened %+v", f.Reopened)
	}

	instant := flowRow("", 100, hDecided, 1.0, hStarted, 1.5, hEnded, 1.2) // the start was recorded after the end
	lost := flowRow("", 100, hDecided, 1.0, hLost, 2.0)
	running := flowRow("", 100, hDecided, 1.0, hStarted, 1.0)
	orphan := flowRow("", 100, hDecided, 1.0, hEnded, 9.0)
	f = flowOf(t, []protocol.IssueStatsRow{instant, lost, running, orphan})
	if f.Run.N != 1 || f.Run.Running != 1 || f.Run.Unknown != 1 {
		t.Errorf("run %+v, want one timed, one running, one unknown, the lost start in none", f.Run)
	}
	wantHours(t, "an instant run", f.Run.P50, 0)
	if f.Share.N != 1 || f.Share.Unknown != 1 {
		t.Errorf("share %+v", f.Share)
	}
}

// Kaplan-Meier by hand: 4 issues, closes at 24h and 72h, one open since 48h
// and one since 96h. After 24h: 3/4 open. At 72h two are at risk: 3/8.
func TestIssueClosingIsKaplanMeier(t *testing.T) {
	rows := []protocol.IssueStatsRow{
		flowRow("", 400, hClosed, 24.0), flowRow("", 400, hClosed, 72.0), flowRow("", 48), flowRow("", 96),
	}
	c := flowOf(t, rows).Closing
	if c.N != 4 || c.Closed != 2 {
		t.Fatalf("closing %+v", c)
	}
	want := []cli.IssueStatsClosedDay{{Day: 0, Closed: 0, AtRisk: 4}, {Day: 1, Closed: 0.25, AtRisk: 4}, {Day: 2, Closed: 0.25, AtRisk: 3},
		{Day: 3, Closed: 0.625, AtRisk: 2}, {Day: 4, Closed: 0.625, AtRisk: 1}}
	if len(c.Days) != len(want) {
		t.Fatalf("days %+v, want them to end at day 4, the oldest seen", c.Days)
	}
	for i, w := range want {
		if g := c.Days[i]; g.Day != w.Day || g.AtRisk != w.AtRisk || math.Abs(g.Closed-w.Closed) > 1e-9 {
			t.Errorf("day %d = %+v, want %+v", i, g, w)
		}
	}
	if _, ok := c.At(5); ok {
		t.Error("day 5 is known, though no issue has been seen that long")
	}
	// The closed ones alone would say all of them close by day 3.
	if d, _ := c.At(3); d.Closed > 0.9 {
		t.Errorf("day 3 = %v: the open issues were left out", d.Closed)
	}
}

func TestIssueOpenAges(t *testing.T) {
	var rows []protocol.IssueStatsRow
	for d := 0; d < 12; d++ {
		r := flowRow("bug:n", float64(d)*24*4)
		r.SetTitle([]byte("t"))
		rows = append(rows, r) // ages 0, 4, 8 … 44 days
	}
	rows = append(rows, flowRow("", 1000, hClosed, 1.0))
	o := flowOf(t, rows).Open
	var counts []int
	for _, b := range o.Bins {
		counts = append(counts, b.Count)
	}
	// <1: 0 · 1-3: none · 3-7: 4 · 7-14: 8, 12 · 14-30: 16, 20, 24, 28 · 30+: 32, 36, 40, 44
	for i, w := range []int{1, 0, 1, 2, 4, 4} {
		if i >= len(counts) || counts[i] != w {
			t.Fatalf("bins %v, want 1 0 1 2 4 4", counts)
		}
	}
	if o.N != 12 || len(o.Oldest) != 10 || o.Oldest[0].Age != 44*24*3600 || o.Oldest[9].Age != 8*24*3600 || o.Oldest[0].Title != "t" {
		t.Errorf("n %d, oldest %+v", o.N, o.Oldest)
	}
	wantHours(t, "median age", o.P50, 20*24)
}

// A landing after the run's end is a wait; one before it is not; without one
// the issue is unknown, and an issue that left nothing to land is in neither.
func TestIssueLandingWaitKeepsUnknownApart(t *testing.T) {
	run := []any{hDecided, 1.0, hStarted, 1.0, hEnded, 5.0}
	with := func(more ...any) protocol.IssueStatsRow {
		r := flowRow("", 100, append(append([]any{}, run...), more...)...)
		r.ClosedAt, r.IssueState = ns(hoursAgo(95)), protocol.IssueState_Closed
		return r
	}
	none := with()
	none.SetDeliver(protocol.IssueDeliver_None)
	failed := with()
	failed.CloseReason = protocol.IssueCloseReason_TaskFailed
	during := flowRow("", 100, hDecided, 1.0, hStarted, 1.0, hLanded, 4.0, hEnded, 5.0)
	l := flowOf(t, []protocol.IssueStatsRow{with(hLanded, 8.0), with(hLanded, 15.0), with(), during, none, failed}).Landing
	if l.Of != 4 || l.Known != 3 || l.Unknown != 1 || l.DuringRun != 1 || l.N != 2 {
		t.Errorf("landing %+v, want 4 of which 3 known, one of them during the run", l.IssueStatsSpan)
	}
	wantHours(t, "landing p50", l.P50, 3)
	wantHours(t, "landing p85", l.P85, 10)
	// A second run is another landing: the first one's does not stand for it.
	again := with(hLanded, 8.0, hReopened, 20.0, hDecided, 21.0, hStarted, 21.0, hEnded, 25.0)
	if l := flowOf(t, []protocol.IssueStatsRow{again}).Landing; l.Of != 1 || l.Known != 0 || l.Unknown != 1 {
		t.Errorf("after a second run: %+v", l)
	}
}

func TestIssueKindsAndTheirFilters(t *testing.T) {
	rows := []protocol.IssueStatsRow{
		flowRow("bug:a", 10), flowRow("bug:b", 10, hClosed, 1.0), flowRow("idea:c", 10), flowRow("plain", 10), flowRow("", 10, hClosed, 2.0),
	}
	f := flowOf(t, rows)
	var got []string
	sum := 0.0
	for _, k := range f.Kinds {
		got = append(got, k.Kind)
		sum += *k.NewPerClose
	}
	if strings.Join(got, " ") != "bug: idea: -" {
		t.Fatalf("kinds %v, want bug: idea: - (as issue ls --group key-prefix)", got)
	}
	if b := f.Kinds[0]; b.Issues != 2 || b.Open != 1 || b.Filed != 2 || b.Closed != 1 || b.CloseReasons["dropped"] != 1 {
		t.Errorf("bug: %+v", b)
	}
	if math.Abs(sum-*f.Pace.NewPerClose) > 1e-9 || *f.Pace.NewPerClose != 2.5 {
		t.Errorf("the kinds' new per close add to %v, the total is %v, want 2.5", sum, *f.Pace.NewPerClose)
	}
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"--key-prefix", "bug:"}, 2},
		{[]string{"--key-prefix", "bug:", "--key-prefix", "-"}, 4},
		{[]string{"--exclude-key-prefix", "idea:"}, 4},
		{[]string{"--exclude-key-prefix", "-"}, 3},
		{[]string{"--key-prefix", "bug:", "--exclude-key-prefix", "bug:a"}, 1},
	} {
		st := cli.ComputeIssueStats(rows, parseStats(t, c.args...), flowNow)
		if st.Issues != c.want || st.Total != 5 || st.Figures.Closing.N != c.want {
			t.Errorf("%v: %d of %d issues, figures over %d; want %d", c.args, st.Issues, st.Total, st.Figures.Closing.N, c.want)
		}
		if h := cli.IssueStatsHeading(st); !strings.Contains(h, c.args[1]) {
			t.Errorf("%v: the heading does not name the filter: %s", c.args, h)
		}
	}
}

// argv → server → history → figures: refused before any run, then recorded by
// the task a decision started, and counted.
func TestIssueLandedAgainstAServer(t *testing.T) {
	_, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)
	id, _, err := c.IssueNew(ctx, cli.IssueOpts{Title: "a", Repo: "/r", Agent: "claude", Proposals: []string{"do it"}})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cli.IssueLandedWith(ctx, c, verbLanded(t, "--commit", "0123abcd", id), &out); err == nil || !strings.Contains(err.Error(), "no run") {
		t.Errorf("landed on an issue never decided: err %v, out %q", err, out.String())
	}
	task, err := c.IssueDecide(ctx, id, cli.IssueOpts{Proposal: 0, ProposalPresent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.IssueLandedWith(ctx, c, verbLanded(t, "--commit", "0123abcd", "--task", task), &out); err != nil || !strings.Contains(out.String(), id) {
		t.Fatalf("landed --task: %v, %q", err, out.String())
	}
	rows, err := c.IssueStatsRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	l := cli.ComputeIssueStats(rows, verb.IssueStatsAction{Bucket: verb.IssueStatsBucket3h}, time.Now()).Figures.Landing
	if l.Of != 1 || l.Known != 1 || l.DuringRun != 1 || l.N != 0 || l.P50 != nil {
		t.Errorf("landing %+v, want one known, during the run, with no wait", l)
	}
	out.Reset()
	if err := cli.IssueShowWith(ctx, c, id, false, &out); err != nil || !strings.Contains(out.String(), "commit 0123abcd") {
		t.Errorf("issue show: %v\n%s", err, out.String())
	}
}

// An end nobody saw: the run and what is measured from its end are unknown.
func TestIssueUnseenEndIsUnknown(t *testing.T) {
	r := flowRow("", 100, hDecided, 1.0, hStarted, 1.0, hEnded, 50.0, hLanded, 60.0)
	for n := range r.Events {
		if r.Events[n].Kind == hEnded {
			r.Events[n].At = 0
		}
	}
	f := flowOf(t, []protocol.IssueStatsRow{r})
	if f.Run.N != 0 || f.Run.Unknown != 1 || f.Landing.Known != 0 || f.Landing.Unknown != 1 || f.Landing.N != 0 {
		t.Errorf("run %+v, landing %+v", f.Run, f.Landing)
	}
}

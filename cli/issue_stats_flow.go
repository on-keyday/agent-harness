package cli

import (
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The figures of `issue stats --json`, the WebUI's 統計 view and the TUI's S
// panel beside the buckets (issue tracker spec, amendment of 2026-12-31): the
// pace, where an issue's time goes, the share closed by age, the age of the
// open ones, all of it by kind, reopening, new issues per close, and the wait
// for a landing. ComputeIssueStats calls issueFigures, so they are counted once
// and every surface shows the same numbers.
//
// A value the record does not give is nil (JSON null) and the issue is counted
// as unknown; it is never 0. Every figure carries how many issues it is over.
// There is no forecast from queueing formulas here on purpose: issues are filed
// in bursts, decided by choice and not in order, and the open count grows.

// IssueStatsCloseDays bounds the share-closed-by-age curve, in days.
const IssueStatsCloseDays = 90

// issueStatsOldest is how many of the oldest open issues are named.
const issueStatsOldest = 10

// IssueStatsFigures is every figure. Pace and NewPerClose are about the window
// the buckets cover; the rest is about every issue counted, whenever filed.
type IssueStatsFigures struct {
	Pace IssueStatsPace `json:"pace"`
	// Decision is the wait from filing to the first decision.
	Decision IssueStatsDecision `json:"decision_wait"`
	// Run is the time an issue spent in runs, all of them summed, from a run's
	// start being recorded (it may still queue for a runner) to its end.
	Run IssueStatsRun `json:"run"`
	// Share splits the time from filing to close.
	Share    IssueStatsShare    `json:"share"`
	Closing  IssueStatsClosing  `json:"closing"`
	Open     IssueStatsOpen     `json:"open_age"`
	Reopened IssueStatsReopened `json:"reopened"`
	Landing  IssueStatsLanding  `json:"landing_wait"`
	// CloseReasons counts the closed issues by reason, every reason present.
	CloseReasons map[string]int `json:"close_reasons"`
	// Kinds is one entry per key prefix, in `issue ls --group key-prefix`'s
	// order: byte order, the issues of no kind (-) last.
	Kinds []IssueStatsKind `json:"kinds"`
}

// IssueStatsPace is the rate over the window. Trend is "emptying" when more
// close than are filed, and only then DaysToEmpty is set: the open count over
// the difference. Otherwise "growing", or "level" when the two are equal.
type IssueStatsPace struct {
	Days         float64  `json:"days"`
	FiledPerDay  float64  `json:"filed_per_day"`
	ClosedPerDay float64  `json:"closed_per_day"`
	NetPerDay    float64  `json:"net_per_day"` // filed - closed
	Trend        string   `json:"trend"`
	DaysToEmpty  *float64 `json:"days_to_empty"`
	// NewPerClose is the issues filed for each one closed.
	NewPerClose *float64 `json:"new_per_close"`
}

// IssueStatsSpan is a median and an 85th percentile over N values, in seconds.
type IssueStatsSpan struct {
	N   int      `json:"n"`
	P50 *float64 `json:"p50_seconds"`
	P85 *float64 `json:"p85_seconds"`
}

// IssueStatsDecision: Span is by Kaplan-Meier over N issues, so those nobody
// has decided yet (Waiting) or that closed without a decision (Undecided) count
// as "longer than this so far"; a percentile the curve has not reached is nil.
// DecidedOnly is over the decided ones alone, which reads shorter than it is
// while the hard ones wait.
type IssueStatsDecision struct {
	IssueStatsSpan
	Decided     int            `json:"decided"`
	Waiting     int            `json:"waiting"`
	Undecided   int            `json:"closed_undecided"`
	Unknown     int            `json:"unknown"`
	DecidedOnly IssueStatsSpan `json:"decided_only"`
}

// IssueStatsRun is over the issues whose runs have all ended. Running have one
// going; Unknown have a run whose start or end the history does not show.
type IssueStatsRun struct {
	IssueStatsSpan
	Running int `json:"running"`
	Unknown int `json:"unknown"`
}

// IssueStatsShare: of all the time between filing and close of N closed issues,
// the parts spent undecided, in runs, and neither (closed before a reopen, a
// start that failed). A ratio of sums, not a mean of ratios.
type IssueStatsShare struct {
	N         int      `json:"n"`
	Unknown   int      `json:"unknown"`
	Undecided *float64 `json:"undecided"`
	Run       *float64 `json:"run"`
	Other     *float64 `json:"other"`
}

// IssueStatsClosing is the Kaplan-Meier share closed within a number of days
// of filing, an issue still open counting as not closed yet. Days ends at the
// last whole day some issue has lived through (at most IssueStatsCloseDays):
// past it nothing is known.
type IssueStatsClosing struct {
	N      int                   `json:"n"`
	Closed int                   `json:"closed"`
	Days   []IssueStatsClosedDay `json:"days"`
}

// IssueStatsClosedDay: AtRisk issues were still open just before Day's end or
// closed on it, which is what the share at that day rests on.
type IssueStatsClosedDay struct {
	Day    int     `json:"day"`
	Closed float64 `json:"closed"`
	AtRisk int     `json:"at_risk"`
}

// At is the entry of day d, false past the last known day.
func (c IssueStatsClosing) At(d int) (IssueStatsClosedDay, bool) {
	if d < 0 || d >= len(c.Days) {
		return IssueStatsClosedDay{}, false
	}
	return c.Days[d], true
}

// IssueStatsOpen is how long the issues not closed (open and running) have
// existed.
type IssueStatsOpen struct {
	N      int                  `json:"n"`
	P50    *float64             `json:"p50_seconds"`
	Bins   []IssueStatsAgeBin   `json:"bins"`
	Oldest []IssueStatsOldIssue `json:"oldest"`
}

// IssueStatsAgeBin counts ages from FromDays up to ToDays (0 = no end).
type IssueStatsAgeBin struct {
	FromDays int `json:"from_days"`
	ToDays   int `json:"to_days"`
	Count    int `json:"count"`
}

type IssueStatsOldIssue struct {
	ID    string  `json:"id"`
	State string  `json:"state"`
	Key   string  `json:"key"`
	Repo  string  `json:"repo"`
	Title string  `json:"title"`
	Age   float64 `json:"age_seconds"`
}

// IssueStatsReopened: Count of the Of issues that ever closed were reopened.
// Unknown have lost the part of their history that would say.
type IssueStatsReopened struct {
	Count   int      `json:"count"`
	Of      int      `json:"of"`
	Unknown int      `json:"unknown"`
	Rate    *float64 `json:"rate"`
}

// IssueStatsLanding: of the Of issues whose newest run left work to land (it
// succeeded and was asked for a commit or a landing, or a landing was
// reported), Known have a reported landing. The span is over those that landed
// after the run ended, N = Known - DuringRun. The rest, Unknown, wait, never
// landed, or landed with nobody reporting it: the record cannot tell which.
type IssueStatsLanding struct {
	IssueStatsSpan
	Of        int `json:"of"`
	Known     int `json:"known"`
	DuringRun int `json:"during_run"`
	Unknown   int `json:"unknown"`
}

// IssueStatsKind is one key prefix ("-" for none). Filed, Closed and
// NewPerClose are the window's; NewPerClose is this kind's new issues for each
// issue of ANY kind closed, so the kinds add up to the total.
type IssueStatsKind struct {
	Kind         string             `json:"kind"`
	Issues       int                `json:"issues"`
	Open         int                `json:"open"`
	Filed        int                `json:"filed"`
	Closed       int                `json:"closed"`
	NewPerClose  *float64           `json:"new_per_close"`
	Decision     IssueStatsDecision `json:"decision_wait"`
	Run          IssueStatsRun      `json:"run"`
	Closing      IssueStatsClosing  `json:"closing"`
	Reopened     IssueStatsReopened `json:"reopened"`
	CloseReasons map[string]int     `json:"close_reasons"`
}

// issueStatsAgeEdges are the bins' lower bounds, in days.
var issueStatsAgeEdges = []int{0, 1, 3, 7, 14, 30}

const secondsPerDay = 24 * 60 * 60

// issueSample is one duration in seconds: until the thing happened, or until
// now (or the close) with it not having happened.
type issueSample struct {
	at       float64
	happened bool
}

// issueCurveStep: by `at` seconds the share `done` had it happen.
type issueCurveStep struct{ at, done float64 }

// issueCurve is the Kaplan-Meier estimate: one step per time something
// happened. At a tie what happened comes before what was only seen until then.
func issueCurve(samples []issueSample) []issueCurveStep {
	s := append([]issueSample(nil), samples...)
	sort.Slice(s, func(a, b int) bool { return s[a].at < s[b].at })
	var out []issueCurveStep
	left := 1.0
	for i := 0; i < len(s); {
		j, happened := i, 0
		for ; j < len(s) && s[j].at == s[i].at; j++ {
			if s[j].happened {
				happened++
			}
		}
		if happened > 0 {
			left *= 1 - float64(happened)/float64(len(s)-i)
			out = append(out, issueCurveStep{s[i].at, 1 - left})
		}
		i = j
	}
	return out
}

// issueCurveQuantile is the first time the curve reaches q, nil when it does not.
func issueCurveQuantile(c []issueCurveStep, q float64) *float64 {
	for _, s := range c {
		if s.done >= q-1e-9 {
			return &s.at
		}
	}
	return nil
}

func issueSpan(samples []issueSample) IssueStatsSpan {
	c := issueCurve(samples)
	return IssueStatsSpan{N: len(samples), P50: issueCurveQuantile(c, 0.5), P85: issueCurveQuantile(c, 0.85)}
}

// issueSpanOf is issueSpan over values that all happened: the ordinary
// percentiles, by the smallest value at least that share is at or under.
func issueSpanOf(vals []float64) IssueStatsSpan {
	s := make([]issueSample, len(vals))
	for i, v := range vals {
		s[i] = issueSample{v, true}
	}
	return issueSpan(s)
}

// IssueStatsDuration is a figure in seconds for people: 45s, 12m, 3.4h, 7.2d;
// "unknown" for nil.
func IssueStatsDuration(sec *float64) string {
	if sec == nil {
		return "unknown"
	}
	switch s := *sec; {
	case s < 60:
		return fmt.Sprintf("%.0fs", s)
	case s < 3600:
		return fmt.Sprintf("%.0fm", s/60)
	case s < secondsPerDay:
		return fmt.Sprintf("%.1fh", s/3600)
	default:
		return fmt.Sprintf("%.1fd", s/secondsPerDay)
	}
}

func issueRatio(a, b float64) *float64 {
	if b == 0 {
		return nil
	}
	r := a / b
	return &r
}

// issueTimeline is what one row's events say.
type issueTimeline struct {
	decided *float64 // filing to the first decision; nil: none, or not known
	// undecided and run are the totals so far of the time open and in runs.
	undecided, run float64
	runs           int  // runs that ended
	running        bool // one is going
	runUnknown     bool // a run's start or end is missing, or its time is
	reopened       bool
	lastEnd        uint64 // when the newest run ended, 0 = not known
	landed         uint64 // when the newest run landed, 0 = not reported
}

// issueSeconds is the time from a to b in seconds, 0 when b is not after a: a
// task that ended at once has its start recorded after its end.
func issueSeconds(a, b uint64) float64 {
	if b <= a {
		return 0
	}
	return time.Duration(b - a).Seconds()
}

func issueTimelineOf(r protocol.IssueStatsRow) issueTimeline {
	var t issueTimeline
	openSince, isOpen := r.CreatedAt, true
	var start uint64
	started, ended := false, false // the newest run's
	stopOpen := func(at uint64) {
		if isOpen {
			t.undecided += issueSeconds(openSince, at)
			isOpen = false
		}
	}
	for _, e := range r.Events {
		switch e.Kind {
		case protocol.IssueHistoryKind_Decided:
			if t.decided == nil && !r.HistoryTrimmed() {
				d := issueSeconds(r.CreatedAt, e.At)
				t.decided = &d
			}
			stopOpen(e.At)
			if started && !ended {
				t.runUnknown = true
			}
			started, ended = false, false
		case protocol.IssueHistoryKind_StartRefused, protocol.IssueHistoryKind_StartLost, protocol.IssueHistoryKind_Reopened:
			t.reopened = t.reopened || e.Kind == protocol.IssueHistoryKind_Reopened
			openSince, isOpen = e.At, true
		case protocol.IssueHistoryKind_Started:
			start, started, ended = e.At, true, false
			t.lastEnd, t.landed = 0, 0
		case protocol.IssueHistoryKind_Ended:
			// A second end only replaces a provisional reason (see closed_at).
			if ended {
				continue
			}
			if e.At == 0 { // ended while no server was there to see it
				t.runUnknown = true
			} else if started {
				t.run += issueSeconds(start, e.At)
				t.runs++
			} else {
				t.runUnknown = true
			}
			ended, t.lastEnd = true, e.At
		case protocol.IssueHistoryKind_Closed:
			stopOpen(e.At)
		case protocol.IssueHistoryKind_Landed:
			if t.landed == 0 {
				t.landed = e.At
			}
		}
	}
	t.running = r.IssueState == protocol.IssueState_Running
	if started && !ended && !t.running {
		t.runUnknown = true
	}
	if r.HistoryTrimmed() {
		t.runUnknown = true
	}
	return t
}

// issueLeftWork reports whether r's newest run left something to land.
func issueLeftWork(r protocol.IssueStatsRow) bool {
	d := r.Deliver()
	return r.CloseReason == protocol.IssueCloseReason_TaskSucceeded && d != nil && *d != protocol.IssueDeliver_None
}

// issueReasons are the close reasons, in the wire's order.
var issueReasons = []protocol.IssueCloseReason{protocol.IssueCloseReason_TaskSucceeded, protocol.IssueCloseReason_TaskFailed,
	protocol.IssueCloseReason_TaskCancelled, protocol.IssueCloseReason_Dropped, protocol.IssueCloseReason_Unfinished}

// issueGroupFigures are the figures that hold for any set of issues: all of
// them, or one kind's. Its window counts are the caller's.
type issueGroupFigures struct {
	decision IssueStatsDecision
	run      IssueStatsRun
	share    IssueStatsShare
	closing  IssueStatsClosing
	reopened IssueStatsReopened
	landing  IssueStatsLanding
	reasons  map[string]int
}

func issueFiguresOf(rows []protocol.IssueStatsRow, now time.Time) issueGroupFigures {
	nowNs := uint64(now.UnixNano())
	g := issueGroupFigures{reasons: map[string]int{}}
	for _, r := range issueReasons {
		g.reasons[EnumWireName(r.String())] = 0
	}
	var decision, closing []issueSample
	var decided, runs, lands []float64
	var sumUndecided, sumRun, sumAll float64
	for _, r := range rows {
		t := issueTimelineOf(r)
		closed := r.ClosedAt != 0
		life := issueSeconds(r.CreatedAt, nowNs)
		if closed {
			life = issueSeconds(r.CreatedAt, r.ClosedAt)
			g.closing.Closed++
			g.reasons[EnumWireName(r.CloseReason.String())]++
		}
		closing = append(closing, issueSample{life, closed})

		switch {
		case r.HistoryTrimmed():
			g.decision.Unknown++
		case t.decided != nil:
			g.decision.Decided++
			decided = append(decided, *t.decided)
			decision = append(decision, issueSample{*t.decided, true})
		case closed:
			g.decision.Undecided++
			decision = append(decision, issueSample{life, false})
		default:
			g.decision.Waiting++
			decision = append(decision, issueSample{life, false})
		}

		switch {
		case t.running:
			g.run.Running++
		case t.runUnknown:
			g.run.Unknown++
		case t.runs > 0:
			runs = append(runs, t.run)
		}
		if closed {
			if t.runUnknown {
				g.share.Unknown++
			} else {
				g.share.N++
				sumUndecided, sumRun, sumAll = sumUndecided+t.undecided, sumRun+t.run, sumAll+life
			}
		}

		switch {
		case t.reopened:
			g.reopened.Count++
			g.reopened.Of++
		case r.HistoryTrimmed():
			g.reopened.Unknown++
		case closed:
			g.reopened.Of++
		}

		switch {
		case t.landed != 0 && (t.running || t.lastEnd != 0):
			g.landing.Of++
			g.landing.Known++
			if t.running || t.landed <= t.lastEnd {
				g.landing.DuringRun++
			} else {
				lands = append(lands, issueSeconds(t.lastEnd, t.landed))
			}
		case t.landed != 0 || issueLeftWork(r):
			g.landing.Of++
			g.landing.Unknown++
		}
	}
	g.decision.IssueStatsSpan, g.decision.DecidedOnly = issueSpan(decision), issueSpanOf(decided)
	g.run.IssueStatsSpan, g.landing.IssueStatsSpan = issueSpanOf(runs), issueSpanOf(lands)
	g.reopened.Rate = issueRatio(float64(g.reopened.Count), float64(g.reopened.Of))
	g.share.Undecided, g.share.Run = issueRatio(sumUndecided, sumAll), issueRatio(sumRun, sumAll)
	g.share.Other = issueRatio(max(0, sumAll-sumUndecided-sumRun), sumAll)
	g.closing.N, g.closing.Days = len(rows), issueClosingDays(closing)
	return g
}

func issueClosingDays(samples []issueSample) []IssueStatsClosedDay {
	out := []IssueStatsClosedDay{}
	curve := issueCurve(samples)
	done, next := 0.0, 0
	for d := 0; d <= IssueStatsCloseDays; d++ {
		at := float64(d * secondsPerDay)
		risk := 0
		for _, s := range samples {
			if s.at >= at {
				risk++
			}
		}
		if risk == 0 {
			break
		}
		for ; next < len(curve) && curve[next].at <= at; next++ {
			done = curve[next].done
		}
		out = append(out, IssueStatsClosedDay{Day: d, Closed: done, AtRisk: risk})
	}
	return out
}

func issueOpenAges(rows []protocol.IssueStatsRow, now time.Time) IssueStatsOpen {
	o := IssueStatsOpen{Oldest: []IssueStatsOldIssue{}}
	for i, from := range issueStatsAgeEdges {
		to := 0
		if i+1 < len(issueStatsAgeEdges) {
			to = issueStatsAgeEdges[i+1]
		}
		o.Bins = append(o.Bins, IssueStatsAgeBin{FromDays: from, ToDays: to})
	}
	var ages []float64
	for _, r := range rows {
		if r.ClosedAt != 0 {
			continue
		}
		age := issueSeconds(r.CreatedAt, uint64(now.UnixNano()))
		ages = append(ages, age)
		for i := len(o.Bins) - 1; i >= 0; i-- {
			if age >= float64(o.Bins[i].FromDays*secondsPerDay) {
				o.Bins[i].Count++
				break
			}
		}
		o.Oldest = append(o.Oldest, IssueStatsOldIssue{ID: hex.EncodeToString(r.Id.Id[:]), State: EnumWireName(r.IssueState.String()),
			Key: string(r.Key), Repo: string(r.Repo), Title: string(r.Title), Age: age})
	}
	o.N, o.P50 = len(ages), issueSpanOf(ages).P50
	sort.SliceStable(o.Oldest, func(a, b int) bool { return o.Oldest[a].Age > o.Oldest[b].Age })
	if len(o.Oldest) > issueStatsOldest {
		o.Oldest = o.Oldest[:issueStatsOldest]
	}
	return o
}

// issueKinds is rows by key prefix, and the prefixes' words in the order
// `issue ls --group key-prefix` lists them.
func issueKinds(rows []protocol.IssueStatsRow) (words []string, by map[string][]protocol.IssueStatsRow) {
	by = map[string][]protocol.IssueStatsRow{}
	keys := make([]protocol.IssueRow, len(rows))
	for i, r := range rows {
		keys[i].Key = r.Key
		w := verb.IssueRepoWord(verb.IssueKeyPrefix(string(r.Key)))
		by[w] = append(by[w], r)
	}
	for _, g := range verb.GroupIssueRows(keys, verb.IssueGroupKeyPrefix) {
		words = append(words, g.Word())
	}
	return words, by
}

// IssueStatsKindChoices are the kinds rows hold, as --key-prefix takes them.
func IssueStatsKindChoices(rows []protocol.IssueStatsRow) []string {
	words, _ := issueKinds(rows)
	return words
}

// issueFigures computes the figures over rows, the issues st counted: its
// buckets are the window.
func issueFigures(rows []protocol.IssueStatsRow, st IssueStats, now time.Time) IssueStatsFigures {
	all := issueFiguresOf(rows, now)
	f := IssueStatsFigures{Decision: all.decision, Run: all.run, Share: all.share, Closing: all.closing, Reopened: all.reopened,
		Landing: all.landing, CloseReasons: all.reasons, Open: issueOpenAges(rows, now), Kinds: []IssueStatsKind{}}
	if len(st.Buckets) == 0 {
		return f
	}
	from, to := st.Buckets[0].Start, st.Buckets[len(st.Buckets)-1].End
	in := func(ns uint64) bool {
		t := time.Unix(0, int64(ns))
		return ns != 0 && !t.Before(from) && t.Before(to)
	}
	p := &f.Pace
	// The window ends now, not at the last bucket's end, which is still to come.
	p.Days = now.Sub(from).Seconds() / secondsPerDay
	if p.Days > 0 {
		p.FiledPerDay, p.ClosedPerDay = float64(st.Filed)/p.Days, float64(st.Closed)/p.Days
		p.NetPerDay = float64(st.Filed-st.Closed) / p.Days
	}
	switch {
	case st.Closed > st.Filed:
		p.Trend, p.DaysToEmpty = "emptying", issueRatio(float64(f.Open.N), math.Abs(p.NetPerDay))
	case st.Closed < st.Filed:
		p.Trend = "growing"
	default:
		p.Trend = "level"
	}
	p.NewPerClose = issueRatio(float64(st.Filed), float64(st.Closed))
	words, by := issueKinds(rows)
	for _, w := range words {
		g := issueFiguresOf(by[w], now)
		k := IssueStatsKind{Kind: w, Issues: len(by[w]), Open: g.closing.N - g.closing.Closed, Decision: g.decision, Run: g.run,
			Closing: g.closing, Reopened: g.reopened, CloseReasons: g.reasons}
		for _, r := range by[w] {
			if in(r.CreatedAt) {
				k.Filed++
			}
			if in(r.ClosedAt) {
				k.Closed++
			}
		}
		k.NewPerClose = issueRatio(float64(k.Filed), float64(st.Closed))
		f.Kinds = append(f.Kinds, k)
	}
	return f
}

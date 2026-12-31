//go:build js

package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"syscall/js"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// `issue stats` on the WebUI (docs/superpowers/specs/2026-12-09-issue-tracker-
// design.md, Amendment 10). The counting is cli.ComputeIssueStats and the
// grammar verb.ParseCmdIssueStats on every path, so the page only draws:
//
//   - harness.issueStats(tokens) → Promise<stats>: the command line's
//     `issue stats <tokens>`; stats.text is what the CLI prints.
//   - harness.issueStatsRows() → Promise<{rows}>: the server's rows, once. The
//     統計 view holds them and re-counts on every select change through
//   - harness.issueStatsCompute(rows, tokens, nowMs) → stats | {error}: pure,
//     no server, so a select costs no round trip and a node test drives the
//     real counting (webui/static/issue_stats_test.mjs).
//
// Buckets are cut on the browser's clock: Go's js/wasm Local is the offset the
// browser's Date reports. A stats object is {text, heading, bucket,
// bucketChoices, buckets, issues, total, filed, closed, open, repo, repos};
// each bucket {start, end (unix ms), label (01-02 15:04; 01-02 for 1d), filed,
// closed, open}; repos the repo words of every row in `issue ls --group repo`'s
// order (- for none, last); kinds the key prefixes of every row the same way.
// figures is cli.IssueStatsFigures as --json prints it (cli/issue_stats_flow.go),
// null for a value that is not known.

// issueStatsRowJS is one row for JS: the times as decimal nanosecond strings
// (a unix-ns value does not fit a JS number), "0" = not closed; events are
// [kind, time] pairs; deliver "" = no decision.
func issueStatsRowJS(r protocol.IssueStatsRow) map[string]any {
	events := make([]any, 0, len(r.Events))
	for _, e := range r.Events {
		events = append(events, []any{verb.EnumWireName(e.Kind.String()), strconv.FormatUint(e.At, 10)})
	}
	deliver := ""
	if d := r.Deliver(); d != nil {
		deliver = verb.EnumWireName(d.String())
	}
	return map[string]any{
		"id": hex.EncodeToString(r.Id.Id[:]), "state": verb.EnumWireName(r.IssueState.String()),
		"filedNs": strconv.FormatUint(r.CreatedAt, 10), "closedNs": strconv.FormatUint(r.ClosedAt, 10), "repo": string(r.Repo),
		"key": string(r.Key), "title": string(r.Title), "closeReason": verb.EnumWireName(r.CloseReason.String()),
		"trimmed": r.HistoryTrimmed(), "deliver": deliver, "events": events,
	}
}

// issueStatsEnum is the member of a wire enum that word names; the bridge wrote
// the word from the same names (issueStatsRowJS), so ok is false only for an
// absent or foreign one.
func issueStatsEnum[E interface {
	~uint8
	String() string
}](word string) (E, bool) {
	for n := 0; word != "" && n < 256; n++ {
		if e := E(n); verb.EnumWireName(e.String()) == word {
			return e, true
		}
	}
	return 0, false
}

// issueStatsRowsFromJS reads issueStatsRowJS objects back. A field that is
// absent is the row's zero.
func issueStatsRowsFromJS(v js.Value) []protocol.IssueStatsRow {
	if v.Type() != js.TypeObject {
		return nil
	}
	text := func(v js.Value) string {
		if v.Type() == js.TypeString {
			return v.String()
		}
		return ""
	}
	num := func(v js.Value) uint64 {
		n, _ := strconv.ParseUint(text(v), 10, 64)
		return n
	}
	out := make([]protocol.IssueStatsRow, 0, v.Length())
	for i := 0; i < v.Length(); i++ {
		o := v.Index(i)
		r := protocol.IssueStatsRow{CreatedAt: num(o.Get("filedNs")), ClosedAt: num(o.Get("closedNs"))}
		if raw, err := hex.DecodeString(text(o.Get("id"))); err == nil && len(raw) == len(r.Id.Id) {
			copy(r.Id.Id[:], raw)
		}
		if r.ClosedAt != 0 {
			r.IssueState = protocol.IssueState_Closed
		} else if st, ok := issueStatsEnum[protocol.IssueState](text(o.Get("state"))); ok {
			r.IssueState = st
		}
		r.CloseReason, _ = issueStatsEnum[protocol.IssueCloseReason](text(o.Get("closeReason")))
		if d, ok := issueStatsEnum[protocol.IssueDeliver](text(o.Get("deliver"))); ok {
			r.SetDecisionPresent(true)
			r.SetDeliver(d)
		}
		r.SetHistoryTrimmed(o.Get("trimmed").Truthy())
		r.SetRepo([]byte(text(o.Get("repo"))))
		r.SetKey([]byte(text(o.Get("key"))))
		r.SetTitle([]byte(text(o.Get("title"))))
		if ev := o.Get("events"); ev.Type() == js.TypeObject {
			var events []protocol.IssueStatsEvent
			for n := 0; n < ev.Length(); n++ {
				if k, ok := issueStatsEnum[protocol.IssueHistoryKind](text(ev.Index(n).Index(0))); ok {
					events = append(events, protocol.IssueStatsEvent{Kind: k, At: num(ev.Index(n).Index(1))})
				}
			}
			r.SetEvents(events)
		}
		out = append(out, r)
	}
	return out
}

// issueStatsJS counts rows as a describes at now and shapes the answer.
func issueStatsJS(rows []protocol.IssueStatsRow, a verb.IssueStatsAction, now time.Time) (map[string]any, error) {
	var text bytes.Buffer
	st, err := cli.IssueStatsRender(&text, rows, a, now)
	if err != nil {
		return nil, err
	}
	layout := "01-02 15:04"
	if a.Bucket == verb.IssueStatsBucket1d {
		layout = "01-02"
	}
	buckets := make([]any, 0, len(st.Buckets))
	for _, b := range st.Buckets {
		buckets = append(buckets, map[string]any{
			"start": float64(b.Start.UnixMilli()), "end": float64(b.End.UnixMilli()), "label": b.Start.Format(layout),
			"filed": float64(b.Filed), "closed": float64(b.Closed), "open": float64(b.Open),
		})
	}
	words := cli.IssueStatsRepoChoices(rows)
	repos := make([]any, 0, len(words))
	for _, w := range words {
		repos = append(repos, w)
	}
	kindWords := cli.IssueStatsKindChoices(rows)
	kinds := make([]any, 0, len(kindWords))
	for _, w := range kindWords {
		kinds = append(kinds, w)
	}
	figures, err := json.Marshal(st.Figures)
	if err != nil {
		return nil, err
	}
	choices := make([]any, 0, len(verb.IssueStatsBucketNames))
	for _, n := range verb.IssueStatsBucketNames {
		choices = append(choices, n)
	}
	return map[string]any{
		"text": text.String(), "heading": cli.IssueStatsHeading(st), "bucket": st.Bucket.String(), "bucketChoices": choices,
		"repo": st.Repo, "buckets": buckets, "issues": float64(st.Issues), "total": float64(st.Total),
		"filed": float64(st.Filed), "closed": float64(st.Closed), "open": float64(st.Open), "repos": repos,
		"kinds": kinds, "figures": js.Global().Get("JSON").Call("parse", string(figures)),
	}, nil
}

// harnessIssueStats(tokens) → Promise<stats>: `issue stats <tokens>`.
func harnessIssueStats(this js.Value, args []js.Value) any {
	a, perr := verb.ParseCmdIssueStats(verb.WebUI, issueTokens(args), nil)
	return issuePromise(func(c *cli.Client) (any, error) {
		if perr != nil {
			return nil, perr
		}
		rows, err := c.IssueStatsRows(rootCtx)
		if err != nil {
			return nil, err
		}
		return issueStatsJS(rows, a, time.Now())
	})
}

// harnessIssueStatsRows() → Promise<{rows}>: every issue the operator sees, as
// stats rows (issueStatsRowJS).
func harnessIssueStatsRows(this js.Value, args []js.Value) any {
	return issuePromise(func(c *cli.Client) (any, error) {
		rows, err := c.IssueStatsRows(rootCtx)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(rows))
		for _, r := range rows {
			out = append(out, issueStatsRowJS(r))
		}
		return map[string]any{"rows": out}, nil
	})
}

// harnessIssueStatsCompute(rows, tokens, nowMs) → stats, or {error} when the
// tokens do not parse. nowMs absent or 0 = now.
func harnessIssueStatsCompute(this js.Value, args []js.Value) any {
	var rows []protocol.IssueStatsRow
	if len(args) > 0 {
		rows = issueStatsRowsFromJS(args[0])
	}
	var tokens []string
	if len(args) > 1 {
		tokens = commandFields(args[1])
	}
	now := time.Now()
	if len(args) > 2 && args[2].Type() == js.TypeNumber && args[2].Float() != 0 {
		now = time.UnixMilli(int64(args[2].Float()))
	}
	a, err := verb.ParseCmdIssueStats(verb.WebUI, tokens, nil)
	if err != nil {
		return js.ValueOf(map[string]any{"error": "issue stats: " + err.Error()})
	}
	st, err := issueStatsJS(rows, a, now)
	if err != nil {
		return js.ValueOf(map[string]any{"error": err.Error()})
	}
	return js.ValueOf(st)
}

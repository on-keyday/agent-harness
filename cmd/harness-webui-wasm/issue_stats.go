//go:build js

package main

import (
	"bytes"
	"encoding/hex"
	"sort"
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
// closed, open}; repos the repo words of every row (- for none), sorted.

// issueStatsRowJS is one row for JS: the times as decimal nanosecond strings
// (a unix-ns value does not fit a JS number), "0" = not closed.
func issueStatsRowJS(r protocol.IssueStatsRow) map[string]any {
	return map[string]any{
		"id": hex.EncodeToString(r.Id.Id[:]), "state": verb.EnumWireName(r.IssueState.String()),
		"filedNs": strconv.FormatUint(r.CreatedAt, 10), "closedNs": strconv.FormatUint(r.ClosedAt, 10), "repo": string(r.Repo),
	}
}

// issueStatsRowsFromJS reads issueStatsRowJS objects back.
func issueStatsRowsFromJS(v js.Value) []protocol.IssueStatsRow {
	if v.Type() != js.TypeObject {
		return nil
	}
	num := func(o js.Value, k string) uint64 {
		if s := o.Get(k); s.Type() == js.TypeString {
			n, _ := strconv.ParseUint(s.String(), 10, 64)
			return n
		}
		return 0
	}
	out := make([]protocol.IssueStatsRow, 0, v.Length())
	for i := 0; i < v.Length(); i++ {
		o := v.Index(i)
		r := protocol.IssueStatsRow{CreatedAt: num(o, "filedNs"), ClosedAt: num(o, "closedNs")}
		if r.ClosedAt != 0 {
			r.IssueState = protocol.IssueState_Closed
		}
		if repo := o.Get("repo"); repo.Type() == js.TypeString {
			r.SetRepo([]byte(repo.String()))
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
	seen := map[string]bool{}
	var words []string
	for _, r := range rows {
		if w := cli.IssueStatsRepoWord(string(r.Repo)); !seen[w] {
			seen[w] = true
			words = append(words, w)
		}
	}
	sort.Strings(words)
	repos := make([]any, 0, len(words))
	for _, w := range words {
		repos = append(repos, w)
	}
	choices := make([]any, 0, len(verb.IssueStatsBucketNames))
	for _, n := range verb.IssueStatsBucketNames {
		choices = append(choices, n)
	}
	return map[string]any{
		"text": text.String(), "heading": cli.IssueStatsHeading(st), "bucket": st.Bucket.String(), "bucketChoices": choices,
		"repo": st.Repo, "buckets": buckets, "issues": float64(st.Issues), "total": float64(st.Total),
		"filed": float64(st.Filed), "closed": float64(st.Closed), "open": float64(st.Open), "repos": repos,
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

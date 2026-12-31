package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// `issue stats` (docs/superpowers/specs/2026-12-09-issue-tracker-design.md,
// Amendment 10). The server answers one row per issue the caller sees, with
// its filing time and the time it last closed (server/issue_stats.go defines
// that); ComputeIssueStats is the ONE place the rows become buckets. The CLI,
// the TUI's S summary, the WebUI's 統計 view (through the wasm bridge) and MCP
// all count through it, so no surface can bucket an issue differently. The
// figures beside the buckets are issue_stats_flow.go's, computed by it too; the
// text form prints the buckets, --json everything.

// IssueStatsRows asks the server for every issue the caller sees, as stats rows.
func (c *Client) IssueStatsRows(ctx context.Context) ([]protocol.IssueStatsRow, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_IssueStats}}
	req.SetIssueStats(protocol.IssueStatsRequest{})
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.Kind != protocol.TaskControlKind_IssueStats {
		return nil, fmt.Errorf("issue stats: unexpected response kind %v", resp.Kind)
	}
	r := resp.IssueStats()
	if r == nil {
		return nil, fmt.Errorf("issue stats: empty response")
	}
	if err := issueStatusError("stats", r.Status, r.Message); err != nil {
		return nil, err
	}
	var body protocol.IssueStatsBody
	if err := ReadResponseBody(ctx, c.Transport(), r.StreamId, &body); err != nil {
		return nil, fmt.Errorf("issue stats: %w", err)
	}
	return body.Rows, nil
}

// IssueStatsBucketCount is one bucket: [Start, End) on the local clock, the
// issues filed in it, those whose close (the server's closed_at) falls in it,
// and how many were filed and not closed at End.
type IssueStatsBucketCount struct {
	Start, End          time.Time
	Filed, Closed, Open int
}

// IssueStatsRepoChoices are the repo words of rows, in `issue ls --group
// repo`'s order (verb.IssueRepoChoices: byte order, - for no repo last).
func IssueStatsRepoChoices(rows []protocol.IssueStatsRow) []string {
	list := make([]protocol.IssueRow, len(rows))
	for i, r := range rows {
		list[i].Repo = r.Repo
	}
	return verb.IssueRepoChoices(list)
}

// IssueStats is ComputeIssueStats's answer.
type IssueStats struct {
	Bucket verb.IssueStatsBucket
	// Repo is --repo as given ("" = every repo).
	Repo string
	// Issues is how many issues the counts are over (after --repo); Total is
	// every issue the answer held.
	Issues, Total int
	// Filed and Closed are the window's sums; Open is the open count now (the
	// last bucket's).
	Filed, Closed, Open int
	Buckets             []IssueStatsBucketCount
	// KeyPrefixes and ExcludeKeyPrefixes are the flags as given.
	KeyPrefixes, ExcludeKeyPrefixes []string
	// Figures are over the same issues (issue_stats_flow.go).
	Figures IssueStatsFigures
}

// issueStatsFloor is the start of the bucket holding t: the local clock hour
// rounded down to a multiple of the bucket's hours (midnight for 1d).
func issueStatsFloor(t time.Time, b verb.IssueStatsBucket) time.Time {
	h := b.Hours()
	if h >= 24 {
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	}
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour()-t.Hour()%h, 0, 0, 0, t.Location())
}

// issueStatsStep is the bucket start n buckets after start (n < 0: before).
// Written in clock fields, so a 1d bucket is a calendar day across a DST change.
func issueStatsStep(start time.Time, b verb.IssueStatsBucket, n int) time.Time {
	if b.Hours() >= 24 {
		return time.Date(start.Year(), start.Month(), start.Day()+n, 0, 0, 0, 0, start.Location())
	}
	return time.Date(start.Year(), start.Month(), start.Day(), start.Hour()+n*b.Hours(), 0, 0, 0, start.Location())
}

// ComputeIssueStats buckets rows as a describes, on now's clock (its Location):
// the first bucket holds now - a.Since (a.Since 0: IssueStatsDefaultBuckets
// buckets in all), the last holds now. A time on a bucket's start belongs to
// that bucket. Open at a bucket's end counts every row, not only those filed
// in the window: filed before End minus closed before End.
func ComputeIssueStats(rows []protocol.IssueStatsRow, a verb.IssueStatsAction, now time.Time) IssueStats {
	st := IssueStats{Bucket: a.Bucket, Repo: a.Repo, Total: len(rows), KeyPrefixes: a.KeyPrefixes, ExcludeKeyPrefixes: a.ExcludeKeyPrefixes}
	last := issueStatsFloor(now, a.Bucket)
	first := issueStatsStep(last, a.Bucket, -(verb.IssueStatsDefaultBuckets - 1))
	if a.Since > 0 {
		first = issueStatsFloor(now.Add(-a.Since), a.Bucket)
	}
	// The grammar refuses a --since past the bound; a caller that built the
	// action itself is held to it here, keeping the newest buckets.
	if oldest := issueStatsStep(last, a.Bucket, -(verb.IssueStatsMaxBuckets - 1)); first.Before(oldest) {
		first = oldest
	}
	for s := first; !s.After(last); {
		e := issueStatsStep(s, a.Bucket, 1)
		if !e.After(s) { // a clock that repeats an hour (DST ends): step by the length
			e = s.Add(a.Bucket.Duration())
		}
		st.Buckets = append(st.Buckets, IssueStatsBucketCount{Start: s, End: e})
		s = e
	}
	in := func(ns uint64, b IssueStatsBucketCount) bool {
		t := time.Unix(0, int64(ns))
		return !t.Before(b.Start) && t.Before(b.End)
	}
	before := func(ns uint64, end time.Time) bool { return time.Unix(0, int64(ns)).Before(end) }
	counted := make([]protocol.IssueStatsRow, 0, len(rows))
	for _, r := range rows {
		if !a.Admits(string(r.Repo), string(r.Key)) {
			continue
		}
		counted = append(counted, r)
		st.Issues++
		for i := range st.Buckets {
			b := &st.Buckets[i]
			if in(r.CreatedAt, *b) {
				b.Filed++
			}
			if r.ClosedAt != 0 && in(r.ClosedAt, *b) {
				b.Closed++
			}
			if before(r.CreatedAt, b.End) && !(r.ClosedAt != 0 && before(r.ClosedAt, b.End)) {
				b.Open++
			}
		}
	}
	for _, b := range st.Buckets {
		st.Filed += b.Filed
		st.Closed += b.Closed
	}
	if n := len(st.Buckets); n > 0 {
		st.Open = st.Buckets[n-1].Open
	}
	st.Figures = issueFigures(counted, st, now)
	return st
}

// issueStatsClock is a bucket start as the text prints it.
const issueStatsClock = "2006-01-02 15:04"

// IssueStatsHeading is the line above the buckets: the window, the repo and
// how many issues the counts are over.
func IssueStatsHeading(st IssueStats) string {
	repo := st.Repo
	if repo == "" {
		repo = "all"
	}
	from, to := "-", "-"
	if n := len(st.Buckets); n > 0 {
		from, to = st.Buckets[0].Start.Format(issueStatsClock), st.Buckets[n-1].End.Format(issueStatsClock+" -07:00")
	}
	kinds := ""
	if len(st.KeyPrefixes) > 0 {
		kinds += " · key " + IssueOneLine(strings.Join(st.KeyPrefixes, ", "))
	}
	if len(st.ExcludeKeyPrefixes) > 0 {
		kinds += " · without key " + IssueOneLine(strings.Join(st.ExcludeKeyPrefixes, ", "))
	}
	return fmt.Sprintf("issue stats: bucket %s · %d buckets %s → %s · repo %s%s · %d of %d issues",
		st.Bucket, len(st.Buckets), from, to, repo, kinds, st.Issues, st.Total)
}

// IssueStatsText writes `issue stats`: the heading, one row per bucket (every
// count printed, 0 included), then the window's totals and the open count now.
func IssueStatsText(out io.Writer, st IssueStats) error {
	var b strings.Builder
	b.WriteString(IssueStatsHeading(st) + "\n")
	fmt.Fprintf(&b, "%-16s  %6s  %6s  %6s\n", "start", "filed", "closed", "open")
	for _, k := range st.Buckets {
		fmt.Fprintf(&b, "%-16s  %6d  %6d  %6d\n", k.Start.Format(issueStatsClock), k.Filed, k.Closed, k.Open)
	}
	fmt.Fprintf(&b, "%-16s  %6d  %6d  %6d now\n", "total", st.Filed, st.Closed, st.Open)
	_, err := io.WriteString(out, b.String())
	return err
}

type issueStatsBucketJSON struct {
	Start  string `json:"start"`
	End    string `json:"end"`
	Filed  int    `json:"filed"`
	Closed int    `json:"closed"`
	Open   int    `json:"open"`
}

type issueStatsJSON struct {
	Bucket  string                 `json:"bucket"`
	Repo    string                 `json:"repo"`
	Issues  int                    `json:"issues"`
	Total   int                    `json:"total"`
	Filed   int                    `json:"filed"`
	Closed  int                    `json:"closed"`
	Open    int                    `json:"open"`
	Buckets []issueStatsBucketJSON `json:"buckets"`
	// The filters by kind as given, [] for none.
	KeyPrefixes        []string `json:"key_prefixes"`
	ExcludeKeyPrefixes []string `json:"exclude_key_prefixes"`
	IssueStatsFigures
}

// IssueStatsJSON writes `issue stats --json`: bucket starts and ends in
// RFC 3339 with the local offset the buckets were cut on.
func IssueStatsJSON(out io.Writer, st IssueStats) error {
	j := issueStatsJSON{Bucket: st.Bucket.String(), Repo: st.Repo, Issues: st.Issues, Total: st.Total,
		Filed: st.Filed, Closed: st.Closed, Open: st.Open, Buckets: []issueStatsBucketJSON{},
		KeyPrefixes: append([]string{}, st.KeyPrefixes...), ExcludeKeyPrefixes: append([]string{}, st.ExcludeKeyPrefixes...), IssueStatsFigures: st.Figures}
	for _, k := range st.Buckets {
		j.Buckets = append(j.Buckets, issueStatsBucketJSON{Start: k.Start.Format(time.RFC3339), End: k.End.Format(time.RFC3339),
			Filed: k.Filed, Closed: k.Closed, Open: k.Open})
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(j)
}

// issueSparkRunes are the eight block heights a sparkline draws with.
var issueSparkRunes = []rune("▁▂▃▄▅▆▇█")

// IssueStatsSparkline draws vals as one block per value, scaled to the largest
// (0 always draws the lowest block, so a quiet bucket is still a cell). An
// empty list draws nothing.
func IssueStatsSparkline(vals []int) string {
	top := 0
	for _, v := range vals {
		top = max(top, v)
	}
	var b strings.Builder
	for _, v := range vals {
		n := 0
		if top > 0 {
			n = v * (len(issueSparkRunes) - 1) / top
		}
		b.WriteRune(issueSparkRunes[n])
	}
	return b.String()
}

// IssueStatsSeries is one count of every bucket, in order: filed, closed or open.
func IssueStatsSeries(st IssueStats, pick func(IssueStatsBucketCount) int) []int {
	out := make([]int, len(st.Buckets))
	for i, b := range st.Buckets {
		out[i] = pick(b)
	}
	return out
}

// IssueStatsRender writes what `issue stats` prints for rows: text or --json.
// A surface that fetched the rows itself (the wasm bridge) renders through it.
func IssueStatsRender(out io.Writer, rows []protocol.IssueStatsRow, a verb.IssueStatsAction, now time.Time) (IssueStats, error) {
	st := ComputeIssueStats(rows, a, now)
	if a.JSON {
		return st, IssueStatsJSON(out, st)
	}
	return st, IssueStatsText(out, st)
}

// IssueStatsWith runs issue stats on a long-lived client.
func IssueStatsWith(ctx context.Context, c *Client, a verb.IssueStatsAction, out io.Writer) error {
	rows, err := c.IssueStatsRows(ctx)
	if err != nil {
		return err
	}
	_, err = IssueStatsRender(out, rows, a, time.Now())
	return err
}

// IssueStatsOut is issue stats for the CLI: dial, run, close.
func IssueStatsOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.IssueStatsAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return IssueStatsWith(ctx, c, a, out) })
}

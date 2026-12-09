//go:build !js

package cli_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

var jst = time.FixedZone("JST", 9*3600)

func jstAt(day, hour, min int) time.Time { return time.Date(2026, 12, day, hour, min, 0, 0, jst) }

func ns(t time.Time) uint64 { return uint64(t.UnixNano()) }

func statsRow(repo string, filed time.Time, closed time.Time) protocol.IssueStatsRow {
	r := protocol.IssueStatsRow{CreatedAt: ns(filed), IssueState: protocol.IssueState_Open}
	if !closed.IsZero() {
		r.ClosedAt, r.IssueState = ns(closed), protocol.IssueState_Closed
	}
	r.SetRepo([]byte(repo))
	return r
}

func parseStats(t *testing.T, args ...string) verb.IssueStatsAction {
	t.Helper()
	a, err := verb.ParseCmdIssueStats(verb.CLI, args, nil)
	if err != nil {
		t.Fatalf("issue stats %v: %v", args, err)
	}
	return a
}

// TestIssueStatsBucketsOnTheLocalClock: 3h buckets start at 00, 03, 06 … local
// (here JST, as the operator reads them), 1d at local midnight, and the
// default window is 24 buckets ending with the one holding now.
func TestIssueStatsBucketsOnTheLocalClock(t *testing.T) {
	now := jstAt(10, 4, 30)
	st := cli.ComputeIssueStats(nil, parseStats(t), now)
	if len(st.Buckets) != 24 {
		t.Fatalf("default window: %d buckets, want 24", len(st.Buckets))
	}
	if last := st.Buckets[23]; !last.Start.Equal(jstAt(10, 3, 0)) || !last.End.Equal(jstAt(10, 6, 0)) {
		t.Errorf("last bucket %v..%v, want 03:00..06:00 JST", last.Start, last.End)
	}
	if first := st.Buckets[0]; !first.Start.Equal(jstAt(7, 6, 0)) {
		t.Errorf("first bucket starts %v, want 12-07 06:00 JST (23 buckets of 3h before 03:00)", first.Start)
	}
	day := cli.ComputeIssueStats(nil, parseStats(t, "--bucket", "1d", "--since", "2d"), now)
	if len(day.Buckets) != 3 || !day.Buckets[0].Start.Equal(jstAt(8, 0, 0)) || !day.Buckets[2].End.Equal(jstAt(11, 0, 0)) {
		t.Errorf("1d since 2d: %d buckets from %v", len(day.Buckets), day.Buckets[0].Start)
	}
	hour := cli.ComputeIssueStats(nil, parseStats(t, "--bucket", "1h", "--since", "90m"), now)
	if len(hour.Buckets) != 2 || !hour.Buckets[0].Start.Equal(jstAt(10, 3, 0)) {
		t.Errorf("1h since 90m: %d buckets from %v, want 2 from 03:00", len(hour.Buckets), hour.Buckets[0].Start)
	}
}

// TestIssueStatsBucketEdges: a time on a bucket's start belongs to that bucket,
// one nanosecond before it to the one before.
func TestIssueStatsBucketEdges(t *testing.T) {
	now := jstAt(10, 7, 0)
	edge := jstAt(10, 3, 0)
	rows := []protocol.IssueStatsRow{
		statsRow("/r", edge, time.Time{}),
		statsRow("/r", edge.Add(-time.Nanosecond), edge.Add(3*time.Hour)), // filed 02:59:59.999…, closed on the 06:00 edge
	}
	st := cli.ComputeIssueStats(rows, parseStats(t, "--since", "6h"), now)
	// Buckets: 00:00, 03:00, 06:00.
	got := [][3]int{}
	for _, b := range st.Buckets {
		got = append(got, [3]int{b.Filed, b.Closed, b.Open})
	}
	want := [][3]int{{1, 0, 1}, {1, 0, 2}, {0, 1, 1}}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("filed/closed/open per bucket = %v, want %v", got, want)
	}
}

// TestIssueStatsOpenCountsEveryIssueAndReopenIsNotAClose: an issue filed
// before the window is open inside it until it closes; one the server reports
// with no closed_at (open again after a reopen) is never counted closed; a
// row closed before the window lowers the open count but not the window's
// closed count.
func TestIssueStatsOpenCountsEveryIssueAndReopenIsNotAClose(t *testing.T) {
	now := jstAt(10, 12, 0)
	rows := []protocol.IssueStatsRow{
		statsRow("/r", jstAt(1, 0, 0), time.Time{}),         // long open
		statsRow("/r", jstAt(1, 0, 0), jstAt(2, 0, 0)),      // closed before the window
		statsRow("/r", jstAt(1, 0, 0), jstAt(10, 10, 0)),    // closed in the last-but-one bucket
		statsRow("/r", jstAt(10, 1, 0), time.Time{}),        // reopened: the server sends no closed_at
		statsRow("/r", jstAt(10, 11, 0), jstAt(10, 11, 30)), // filed and closed in one bucket
	}
	st := cli.ComputeIssueStats(rows, parseStats(t, "--since", "6h"), now)
	if st.Filed != 1 || st.Closed != 2 || st.Open != 2 || st.Issues != 5 {
		t.Errorf("totals filed %d closed %d open %d issues %d, want 1 2 2 5", st.Filed, st.Closed, st.Open, st.Issues)
	}
	if first := st.Buckets[0]; first.Open != 3 { // 06:00..09:00: long open, the 10:00 one, the 01:00 one
		t.Errorf("first bucket open %d, want 3", first.Open)
	}
}

// TestIssueStatsEmptyAndRepo: no rows still gives every bucket, each zero; --repo
// matches exactly, and - picks the issues filed with no repo.
func TestIssueStatsEmptyAndRepo(t *testing.T) {
	now := jstAt(10, 12, 0)
	st := cli.ComputeIssueStats(nil, parseStats(t, "--bucket", "1h"), now)
	if len(st.Buckets) != 24 || st.Filed != 0 || st.Open != 0 || st.Issues != 0 {
		t.Errorf("empty: %d buckets, filed %d open %d", len(st.Buckets), st.Filed, st.Open)
	}
	var out bytes.Buffer
	if err := cli.IssueStatsText(&out, st); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(out.String()), "\n"); len(lines) != 27 || !strings.Contains(lines[2], "     0       0       0") {
		t.Errorf("empty text: %d lines, a bucket row %q; want every zero printed", len(lines), lines[2])
	}
	rows := []protocol.IssueStatsRow{statsRow("/src/app", jstAt(10, 11, 0), time.Time{}), statsRow("/src/app/sub", jstAt(10, 11, 0), time.Time{}), statsRow("", jstAt(10, 11, 0), time.Time{})}
	if st := cli.ComputeIssueStats(rows, parseStats(t, "--repo", "/src/app"), now); st.Issues != 1 || st.Total != 3 || st.Filed != 1 {
		t.Errorf("--repo /src/app: issues %d of %d, filed %d; want exactly one", st.Issues, st.Total, st.Filed)
	}
	if st := cli.ComputeIssueStats(rows, parseStats(t, "--repo", "-"), now); st.Issues != 1 {
		t.Errorf("--repo -: %d issues, want the one with no repo", st.Issues)
	}
}

func TestIssueStatsGrammar(t *testing.T) {
	a := parseStats(t)
	if a.Bucket != verb.IssueStatsBucket3h || a.Since != 0 || a.Repo != "" || a.JSON {
		t.Errorf("defaults: %+v", a)
	}
	if a := parseStats(t, "--since", "1d12h", "--bucket", "1d"); a.Since != 36*time.Hour || a.Bucket != verb.IssueStatsBucket1d {
		t.Errorf("--since 1d12h --bucket 1d: %+v", a)
	}
	for _, bad := range [][]string{{"--bucket", "2h"}, {"--since", "-3h"}, {"--since", "soon"}, {"--bucket", "1h", "--since", "999h"}} {
		if _, err := verb.ParseCmdIssueStats(verb.CLI, bad, nil); err == nil {
			t.Errorf("issue stats %v parsed", bad)
		}
	}
	if _, err := verb.ParseCmdIssueStats(verb.CLI, []string{"--bucket", "1h", "--since", "998h"}, nil); err != nil {
		t.Errorf("998h of 1h (1000 buckets) refused: %v", err)
	}
	// A caller that built the action itself is still held to the bound.
	st := cli.ComputeIssueStats(nil, verb.IssueStatsAction{Bucket: verb.IssueStatsBucket1h, Since: 5000 * time.Hour}, jstAt(10, 0, 0))
	if len(st.Buckets) != verb.IssueStatsMaxBuckets {
		t.Errorf("unbounded action: %d buckets, want %d", len(st.Buckets), verb.IssueStatsMaxBuckets)
	}
	sp, _ := verb.Lookup("issue", "stats")
	if len(sp.Sends) != 1 || sp.Sends[0] != protocol.TaskControlKind_IssueStats {
		t.Errorf("issue stats sends %v", sp.Sends)
	}
	help := strings.Join(sp.For(verb.CLI).HelpBlock(0), "\n")
	for _, want := range []string{"issue_edit", "issue_decide", "latest time", "reopened", "--bucket", "--since", "--repo"} {
		if !strings.Contains(help, want) {
			t.Errorf("issue stats help lacks %q", want)
		}
	}
}

func TestIssueStatsSparkline(t *testing.T) {
	if got := cli.IssueStatsSparkline([]int{0, 1, 2, 4, 8}); got != "▁▁▂▄█" {
		t.Errorf("sparkline = %q", got)
	}
	if got := cli.IssueStatsSparkline([]int{0, 0}); got != "▁▁" {
		t.Errorf("all zero = %q", got)
	}
	if got := cli.IssueStatsSparkline(nil); got != "" {
		t.Errorf("empty = %q", got)
	}
}

// TestIssueStatsAgainstAServer: argv → the server's rows → the text and JSON,
// with a close and a reopen in between.
func TestIssueStatsAgainstAServer(t *testing.T) {
	_, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)
	var ids []string
	for _, title := range []string{"a", "b", "c"} {
		id, _, err := c.IssueNew(ctx, cli.IssueOpts{Title: title, Repo: "/r"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	for _, id := range ids[:2] {
		if err := c.IssueClose(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.IssueReopen(ctx, ids[1]); err != nil {
		t.Fatal(err)
	}
	a := parseStats(t, "--json", "--bucket", "1h")
	var out bytes.Buffer
	if err := cli.IssueStatsWith(ctx, c, a, &out); err != nil {
		t.Fatal(err)
	}
	var j struct {
		Bucket                      string
		Issues, Filed, Closed, Open int
		Buckets                     []struct {
			Start               string
			Filed, Closed, Open int
		}
	}
	if err := json.Unmarshal(out.Bytes(), &j); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if j.Bucket != "1h" || j.Issues != 3 || j.Filed != 3 || j.Closed != 1 || j.Open != 2 || len(j.Buckets) != 24 {
		t.Errorf("stats = %+v; want 3 filed, 1 closed (the reopened one is not), 2 open, 24 buckets", j)
	}
	if last := j.Buckets[23]; last.Open != 2 {
		t.Errorf("the bucket holding now = %+v, want open 2", last)
	}
}

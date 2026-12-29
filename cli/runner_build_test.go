package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func runnerWithBuild(reported bool, rev string, dirty bool) protocol.RunnerInfo {
	var r protocol.RunnerInfo
	if reported {
		r.SetBuildReported(true)
		var b protocol.RunnerBuild
		b.SetRevision([]byte(rev))
		b.SetDirty(dirty)
		r.SetBuild(b)
	}
	return r
}

// Three different answers, none elided: a revision, a runner built without
// VCS stamping, and a runner too old to report one. The last two demand
// different actions (rebuild properly vs restart), so they never read alike.
func TestRunnerRevisionLabels(t *testing.T) {
	const full = "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		r           protocol.RunnerInfo
		row, detail string
	}{
		{runnerWithBuild(true, full, false), "0123456789ab", full},
		{runnerWithBuild(true, full, true), "0123456789ab+dirty", full + " DIRTY (the revision does not describe this binary)"},
		{runnerWithBuild(true, "", false), "unstamped", "unknown (runner built without VCS stamping)"},
		{runnerWithBuild(false, "", false), "unreported", "unreported (the runner predates reporting its build: older than any build that does)"},
	}
	for _, tc := range cases {
		if got := RunnerRevisionStr(tc.r, 12); got != tc.row {
			t.Errorf("row %q, want %q", got, tc.row)
		}
		if got := RunnerRevisionDetail(tc.r); got != tc.detail {
			t.Errorf("detail %q, want %q", got, tc.detail)
		}
	}
	if got := RunnerRevisionStr(runnerWithBuild(true, full, false), 8); got != "01234567" {
		t.Errorf("8-hex form %q", got)
	}
}

func TestLsShowsEachRunnersBuild(t *testing.T) {
	const full = "0123456789abcdef0123456789abcdef01234567"
	lr := &protocol.ListResultBody{}
	lr.Runners = []protocol.RunnerInfo{runnerWithBuild(true, full, true), runnerWithBuild(false, "", false)}
	lr.RunnersLen = uint16(len(lr.Runners))

	var human bytes.Buffer
	renderListRunners(lr, listWanted{}, &human)
	if !strings.Contains(human.String(), "rev=0123456789ab+dirty") || !strings.Contains(human.String(), "rev=unreported") {
		t.Errorf("ls rows:\n%s", human.String())
	}

	var js bytes.Buffer
	renderListJSON(lr, listWanted{}, &js)
	var doc struct {
		Runners []map[string]any `json:"runners"`
	}
	if err := json.Unmarshal(js.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Runners) != 2 {
		t.Fatalf("runners: %v", doc.Runners)
	}
	a, b := doc.Runners[0], doc.Runners[1]
	if a["build_reported"] != true || a["build_revision"] != full || a["build_dirty"] != true {
		t.Errorf("reported runner: %v", a)
	}
	// Present on every row, false / "" included (never omitempty).
	if b["build_reported"] != false || b["build_revision"] != "" || b["build_dirty"] != false {
		t.Errorf("unreported runner: %v", b)
	}
}

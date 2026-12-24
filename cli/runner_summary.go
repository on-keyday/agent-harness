package cli

import (
	"fmt"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// RunnerStatusWord is a runner status as the runner tables and the overview
// print it.
func RunnerStatusWord(s protocol.RunnerStatus) string {
	switch s {
	case protocol.RunnerStatus_Idle:
		return "Idle"
	case protocol.RunnerStatus_Busy:
		return "Busy"
	case protocol.RunnerStatus_Draining:
		return "Draining"
	default:
		return "Offline"
	}
}

// RunnerStatusCounts counts rs by RunnerStatusWord's words.
func RunnerStatusCounts(rs []protocol.RunnerInfo) (idle, busy, draining, offline int) {
	for _, r := range rs {
		switch RunnerStatusWord(r.Status) {
		case "Idle":
			idle++
		case "Busy":
			busy++
		case "Draining":
			draining++
		default:
			offline++
		}
	}
	return idle, busy, draining, offline
}

// RunnerSummary is the one-line fleet state the TUI shows above whichever
// table is visible: "runners N: X idle Y busy …". The labels are
// RunnerStatusWord's, lowercased, so the vocabulary is the table's. Idle and
// busy exist on every fleet and keep a zero; draining and offline appear only
// when present.
//
// withheld is the list's runners_withheld: rs is empty because the caller
// lacks runner_view, which the line then says instead of "runners 0". limited
// is its runners_limited: the counts are of the runners runner_view names.
func RunnerSummary(rs []protocol.RunnerInfo, withheld, limited bool) string {
	if withheld && len(rs) == 0 {
		return "runners: " + RunnersWithheldNote
	}
	idle, busy, draining, offline := RunnerStatusCounts(rs)
	var b strings.Builder
	// Beside the count it qualifies, so a clipped bar keeps it.
	mark := ""
	if limited {
		mark = " (limited)"
	}
	fmt.Fprintf(&b, "runners %d%s: %d %s %d %s", len(rs), mark,
		idle, strings.ToLower(RunnerStatusWord(protocol.RunnerStatus_Idle)),
		busy, strings.ToLower(RunnerStatusWord(protocol.RunnerStatus_Busy)))
	if draining > 0 {
		fmt.Fprintf(&b, " %d %s", draining, strings.ToLower(RunnerStatusWord(protocol.RunnerStatus_Draining)))
	}
	if offline > 0 {
		fmt.Fprintf(&b, " %d %s", offline, strings.ToLower(RunnerStatusWord(protocol.RunnerStatus_Offline)))
	}
	return b.String()
}

package cli

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestRunnerSummaryCounts(t *testing.T) {
	mk := func(s protocol.RunnerStatus) protocol.RunnerInfo { return protocol.RunnerInfo{Status: s} }
	got := RunnerSummary([]protocol.RunnerInfo{
		mk(protocol.RunnerStatus_Idle), mk(protocol.RunnerStatus_Busy),
		mk(protocol.RunnerStatus_Busy), mk(protocol.RunnerStatus_Busy),
		mk(protocol.RunnerStatus_Offline),
	}, false, false)
	if want := "runners 5: 1 idle 3 busy 1 offline"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	// A drained runner is counted apart, and only when there is one (above).
	if got, want := RunnerSummary([]protocol.RunnerInfo{mk(protocol.RunnerStatus_Draining)}, false, false), "runners 1: 0 idle 0 busy 1 draining"; got != want {
		t.Errorf("draining summary = %q, want %q", got, want)
	}
	// idle and busy keep their zero; an absent status is omitted.
	if got, want := RunnerSummary(nil, false, false), "runners 0: 0 idle 0 busy"; got != want {
		t.Errorf("empty summary = %q, want %q", got, want)
	}
	// A list withheld for want of runner_view says so instead of "runners 0".
	if got, want := RunnerSummary(nil, true, false), "runners: not shown: needs runner_view"; got != want {
		t.Errorf("withheld summary = %q, want %q", got, want)
	}
	// One limited to named runners marks the count, zero included.
	if got, want := RunnerSummary(nil, false, true), "runners 0 (limited): 0 idle 0 busy"; got != want {
		t.Errorf("limited summary = %q, want %q", got, want)
	}
}

func TestRunnerStatusCounts(t *testing.T) {
	rs := []protocol.RunnerInfo{{Status: protocol.RunnerStatus_Idle}, {Status: protocol.RunnerStatus_Busy}, {Status: protocol.RunnerStatus_Offline}, {Status: protocol.RunnerStatus_Busy}, {Status: protocol.RunnerStatus_Draining}}
	idle, busy, draining, offline := RunnerStatusCounts(rs)
	if idle != 1 || busy != 2 || draining != 1 || offline != 1 {
		t.Fatalf("got %d %d %d %d", idle, busy, draining, offline)
	}
	if RunnerStatusWord(protocol.RunnerStatus_Idle) != "Idle" || RunnerStatusWord(protocol.RunnerStatus_Busy) != "Busy" || RunnerStatusWord(protocol.RunnerStatus_Draining) != "Draining" || RunnerStatusWord(protocol.RunnerStatus_Offline) != "Offline" {
		t.Fatal("status words changed")
	}
}

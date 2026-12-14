package cli

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestParentChangedLabel(t *testing.T) {
	var never protocol.TaskInfo
	if got := ParentChangedLabel(never); got != "" {
		t.Fatalf("never moved: %q, want empty", got)
	}
	op := protocol.TaskInfo{ParentChangedAt: 1, ParentChangedAgeMs: 5000}
	if got := ParentChangedLabel(op); got != "operator (5s ago)" {
		t.Fatalf("operator: %q", got)
	}
	by := protocol.TaskInfo{ParentChangedAt: 1, ParentChangedAgeMs: 120000}
	by.ParentChangedBy.Id[0] = 0xab
	if got := ParentChangedLabel(by); got != "ab000000 (2m ago)" {
		t.Fatalf("task: %q", got)
	}
	hid := protocol.TaskInfo{ParentChangedAt: 1}
	hid.SetParentChangedByHidden(true)
	if got := ParentChangedLabel(hid); got != "hidden (0s ago)" {
		t.Fatalf("hidden: %q", got)
	}
}

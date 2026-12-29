package cli

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The task row names the issue that started it where it names a schedule, and
// says from=issue.
func TestTaskRowNamesItsIssue(t *testing.T) {
	var ti protocol.TaskInfo
	ti.Origin = protocol.CallerOf(protocol.CallerKind_Issue)
	ti.SetIssuePresent(true)
	ti.SetIssueId(protocol.IssueID{Id: [16]byte{0xab, 0xcd, 0xef, 0x01, 0x23}})
	if got := TaskIssueHex(&ti); got != "abcdef0123"+strings.Repeat("0", 22) {
		t.Fatalf("TaskIssueHex = %q", got)
	}
	var none protocol.TaskInfo
	if TaskIssueHex(&none) != "" {
		t.Error("a task no issue started names one")
	}
	row := taskLine(ti, nil, 0, nil, nil)
	if !strings.Contains(row, "  issue=abcdef01") || !strings.Contains(row, "from=issue") {
		t.Errorf("row %q lacks issue=abcdef01 and from=issue", row)
	}
	if strings.Contains(taskLine(none, nil, 0, nil, nil), "issue=") {
		t.Error("a row with no issue prints issue=")
	}
	// watch names it too.
	var ev protocol.TaskStatusEvent
	ev.SetIssuePresent(true)
	ev.SetIssueId(protocol.IssueID{Id: [16]byte{0xab, 0xcd, 0xef, 0x01}})
	if line := taskEventLine(&ev); !strings.Contains(line, " issue=abcdef01") {
		t.Errorf("watch line %q lacks issue=abcdef01", line)
	}
	// --json carries the full id, only when the binding exists.
	if j := newTaskJSON(&ti, nil); j.IssueID != TaskIssueHex(&ti) {
		t.Errorf("json issue_id = %q", j.IssueID)
	}
}

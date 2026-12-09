package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The overview counts the pending entries and the tasks they are on; decided
// entries count for nothing, and each task row names its pending bits.
func TestOverviewCapsRequests(t *testing.T) {
	task := ovTask(7, "/r/web", protocol.LifecycleState_Working, 1)
	in := OverviewInput{Tasks: []protocol.TaskInfo{task}, CapsRequests: []protocol.CapsRequestRow{
		capsRow(7, protocol.Capability_FileRead, protocol.CapsRequestState_Pending, time.Time{}),
		capsRow(7, protocol.Capability_Notify, protocol.CapsRequestState_Pending, time.Time{}),
		capsRow(8, protocol.Capability_HostLog, protocol.CapsRequestState_Rejected, time.Unix(1, 0)),
	}}
	o := BuildOverview(in, ovNow)
	if o.CapsRequestsPending != 2 || o.CapsRequestTasks != 1 || len(o.CapsRequests) != 1 {
		t.Fatalf("counts: %+v", o)
	}
	if r := o.CapsRequests[0]; r.Wanted != "file_read,notify" || r.Repo != "web" || r.TaskID[:2] != "07" {
		t.Errorf("row: %+v", r)
	}
	var b bytes.Buffer
	WriteOverview(&b, o, ovNow)
	out := b.String()
	if !strings.Contains(out, "caps requests: 2 pending on 1 tasks\n") || !strings.Contains(out, "07000000  wanted=file_read,notify") {
		t.Errorf("text:\n%s", out)
	}
	if strings.Index(out, "needs you:") > strings.Index(out, "caps requests:") || strings.Index(out, "caps requests:") > strings.Index(out, "tasks:") {
		t.Errorf("caps requests not between needs you and tasks:\n%s", out)
	}
	blob, _ := json.Marshal(o)
	for _, k := range []string{`"caps_requests_pending":2`, `"caps_request_tasks":1`, `"wanted":"file_read,notify"`} {
		if !bytes.Contains(blob, []byte(k)) {
			t.Errorf("json lacks %s: %s", k, blob)
		}
	}
}

// A list that could not be read prints its error under the line, as every
// other section's source does; JSON carries it too.
func TestOverviewCapsRequestsError(t *testing.T) {
	o := BuildOverview(OverviewInput{CapsRequestsErr: errors.New("boom")}, ovNow)
	var b bytes.Buffer
	WriteOverview(&b, o, ovNow)
	if !strings.Contains(b.String(), "caps requests: 0 pending on 0 tasks\n  error: boom") || o.CapsRequestsErr != "boom" {
		t.Errorf("text:\n%s", b.String())
	}
	if blob, _ := json.Marshal(BuildOverview(OverviewInput{}, ovNow)); !bytes.Contains(blob, []byte(`"caps_requests":[]`)) {
		t.Errorf("an empty overview's rows are not []: %s", blob)
	}
}

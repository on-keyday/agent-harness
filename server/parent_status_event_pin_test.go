package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The tasks.status event a confined subscriber gets for its direct creator
// (the parent hop) is pinned here byte for byte, so that replacing the
// clearing redaction with a projection (authz gate spec D18, F14) cannot
// change today's output.

// parentStatusEventClearReference is redactTaskStatusEvent, the clearing
// redaction, as it stood before the projection replaced it. Test-only; it
// must not change.
func parentStatusEventClearReference(ev *protocol.TaskStatusEvent) {
	ev.SetProgress(nil)
	ev.ProgressAt = 0
	ev.ProgressAgeMs = 0
	ev.SetTitle(nil)
	ev.SetProgramMsg(nil)
}

// populatedTaskStatusEvent is an event with every field and every flag bit
// set, the optional schedule id included.
func populatedTaskStatusEvent(t *testing.T) protocol.TaskStatusEvent {
	t.Helper()
	ev := protocol.TaskStatusEvent{
		Kind:                protocol.StatusEventKind_TaskProgress,
		TaskId:              protocol.TaskID{Id: [16]byte{0xa1, 2, 3}},
		Ts:                  1_800_000_000_000_000_001,
		TaskStatus:          protocol.TaskStatus_Running,
		TaskKind:            protocol.TaskKind_Interactive,
		ExitCode:            3,
		LastOutputAt:        1_800_000_000_000_000_002,
		OutputIdleMs:        1001,
		Viewers:             2,
		Cowriters:           3,
		ProgressAt:          1_800_000_000_000_000_003,
		ProgressAgeMs:       1002,
		Lifecycle:           protocol.LifecycleState_Working,
		LifecycleAt:         1_800_000_000_000_000_004,
		LifecycleAgeMs:      1003,
		ProgramState:        protocol.ProgramState_Blocked,
		ProgramKind:         protocol.ProgramKind_Permission,
		RunMode:             protocol.RunMode_Background,
		EndReason:           protocol.EndReason_Deadline,
		DeadlineNs:          1_800_000_000_000_000_005,
		DeadlineRemainingMs: 1004,
		Run:                 5,
	}
	ev.SetProgress([]byte("progress line"))
	ev.SetTitle([]byte("window title"))
	ev.SetProgramMsg([]byte("program says"))
	ev.SetLiveTerminal(true)
	ev.SetRecording(true)
	ev.SetReservedOneshot(true)
	ev.SetNoPty(true)
	ev.SetSchedulePresent(true)
	ev.SetScheduleId(protocol.ScheduleID{Id: [16]byte{0x5c, 1}})
	ev.SetIssuePresent(true)
	ev.SetIssueId(protocol.IssueID{Id: [16]byte{0x15, 2}})
	ev.SetReserved(0x3)
	assertNoZeroFields(t, ev, map[string]string{})
	for name, on := range map[string]bool{
		"live_terminal": ev.LiveTerminal(), "recording": ev.Recording(),
		"reserved_oneshot": ev.ReservedOneshot(), "no_pty": ev.NoPty(),
		"schedule_present": ev.SchedulePresent(), "issue_present": ev.IssuePresent(), "reserved=0x3": ev.Reserved() == 0x3,
	} {
		if !on {
			t.Fatalf("fixture leaves %s unset", name)
		}
	}
	return ev
}

func encodeTaskStatusEvent(t *testing.T, ev protocol.TaskStatusEvent) []byte {
	t.Helper()
	b, err := ev.Append(nil)
	if err != nil {
		t.Fatalf("encode TaskStatusEvent: %v", err)
	}
	return b
}

// parentStatusEventPinSHA256 is the sha256 of the encoded reference parent-hop
// event of populatedTaskStatusEvent. It changes only when the fixture or the
// encoding changes, never when the redaction is reimplemented.
const parentStatusEventPinSHA256 = "e98c7a519d8650d88ed83c7a0c74322fae634e9b36cf5e06b8a48b5054c3a9ed"

// TestParentStatusEventMatchesClearReference: the parent hop's event is the
// reference's, byte for byte, on an event with everything set.
func TestParentStatusEventMatchesClearReference(t *testing.T) {
	want := populatedTaskStatusEvent(t)
	parentStatusEventClearReference(&want)
	wantBytes := encodeTaskStatusEvent(t, want)
	if sum := sha256.Sum256(wantBytes); hex.EncodeToString(sum[:]) != parentStatusEventPinSHA256 {
		t.Errorf("reference parent event sha256 = %x, pinned %s: the fixture, the encoding or the reference changed",
			sum, parentStatusEventPinSHA256)
	}
	got := parentStatusEvent(populatedTaskStatusEvent(t))
	if gotBytes := encodeTaskStatusEvent(t, got); string(gotBytes) != string(wantBytes) {
		t.Errorf("parent event differs from the clearing reference:\n%s", statusEventFieldDiff(got, want))
	}
}

// statusEventFieldDiff names the TaskStatusEvent struct fields that differ.
func statusEventFieldDiff(got, want protocol.TaskStatusEvent) string {
	gv, wv := reflect.ValueOf(got), reflect.ValueOf(want)
	out := ""
	for i := 0; i < gv.NumField(); i++ {
		f := gv.Type().Field(i)
		g, w := fmt.Sprintf("%+v", pointee(gv.Field(i))), fmt.Sprintf("%+v", pointee(wv.Field(i)))
		same := g == w
		if f.IsExported() {
			same = reflect.DeepEqual(gv.Field(i).Interface(), wv.Field(i).Interface())
		}
		if !same {
			out += fmt.Sprintf("  %s: got %s, want %s\n", f.Name, g, w)
		}
	}
	return out
}

// parentStatusEventLeftOut is every TaskStatusEvent field the parent hop's
// event leaves out: the progress line, the title and the program's message
// are content. A field added later is left out too, until parentStatusEvent
// names it; this test then names it (D18).
var parentStatusEventLeftOut = map[string]bool{
	"ProgressLen": true, "Progress": true, "ProgressAt": true, "ProgressAgeMs": true,
	"TitleLen": true, "Title": true, "ProgramMsgLen": true, "ProgramMsg": true,
}

func TestParentStatusEventLeavesOutExactlyTheListedFields(t *testing.T) {
	ev := parentStatusEvent(populatedTaskStatusEvent(t))
	rv := reflect.ValueOf(ev)
	for i := 0; i < rv.NumField(); i++ {
		name := rv.Type().Field(i).Name
		switch zero := rv.Field(i).IsZero(); {
		case zero && !parentStatusEventLeftOut[name]:
			t.Errorf("TaskStatusEvent.%s is absent from the parent hop's event: a field parentStatusEvent does not name is left out (D18). "+
				"Name it in parentStatusEvent if a confined caller may see it of its creator, or list it in parentStatusEventLeftOut", name)
		case !zero && parentStatusEventLeftOut[name]:
			t.Errorf("TaskStatusEvent.%s is listed as left out but the parent hop's event carries it", name)
		}
	}
}

// parentStatusEvent starts from the zero event and reads the full one only
// field by field (the scan parentRow is held to).
func TestParentStatusEventIsBuiltFieldByField(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "task_event_audience.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var fn *ast.FuncDecl
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "parentStatusEvent" {
			fn = fd
		}
	}
	if fn == nil {
		t.Fatal("parentStatusEvent not found in task_event_audience.go")
	}
	for _, problem := range wholesaleCopies(fn) {
		t.Errorf("parentStatusEvent: %s", problem)
	}
}

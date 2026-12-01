package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The parent row a confined caller gets for its direct creator (the one
// upward hop of listVisibleToCaller) is pinned here byte for byte, so that
// replacing the clear-list redaction with an explicit projection (authz gate
// spec §5.6, B3) cannot change today's output.

// parentRowClearListReference is redactParentTaskInfo as it stood before the
// projection replaced it: the reference the projection's output is compared
// with. It is test-only and must not change.
func parentRowClearListReference(info *protocol.TaskInfo) {
	info.SetRepoPath(nil)
	info.SetWorktreeDir(nil)
	info.SetPrompt(nil)
	info.SetErrorMessage(nil)
	info.SetAgentProfile(nil)
	info.ExtraArgs = protocol.AgentArgs{}
	info.SetSkillsInjected(false)
	info.AssignedTo = protocol.RunnerID{}
	info.SetProgress(nil)
	info.ProgressAt = 0
	info.ProgressAgeMs = 0
	info.SetTitle(nil)
}

// populatedParentRow is a TaskInfo with every field and every bit set,
// reserved bits and the optional schedule id included, and no value that
// depends on the clock: the redaction under test sees everything a row can
// carry.
func populatedParentRow(t *testing.T) protocol.TaskInfo {
	t.Helper()
	info := toTaskInfo(populatedTaskEntry(time.Unix(1_800_000_000, 0)), nil)
	// Server-computed ages are relative to the wall clock; fixed here.
	info.ProgressAgeMs = 1001
	info.LifecycleAgeMs = 1002
	info.AuthorityAgeMs = 1003
	info.DeadlineRemainingMs = 1004
	// What handleList fills after toTaskInfo: schedule binding, descendant
	// count, wait reason and the live-session reads.
	info.SetSchedulePresent(true)
	info.SetScheduleId(protocol.ScheduleID{Id: [16]byte{0x5c, 1}})
	info.Descendants = 7
	info.WaitReason = protocol.WaitReason_AllBusy
	info.LastOutputAt = 1_800_000_000_000_000_000
	info.OutputIdleMs = 1005
	info.Viewers = 2
	info.Cowriters = 3
	info.ExecCount = 4
	info.SetTitle([]byte("window title"))
	info.ProgramState = protocol.ProgramState_Blocked
	info.ProgramKind = protocol.ProgramKind_Permission
	info.SetProgramMsg([]byte("program says"))
	// Every bit of both flag bytes, reserved bits included: is_attached,
	// skills_injected and no_pty come from the entry.
	info.SetLiveTerminal(true)
	info.SetAuthorityActorHidden(true)
	info.SetCancelledByHidden(true)
	info.SetRecording(true)
	info.SetReservedOneshot(true)
	info.SetReserved(0x7f)

	assertNoZeroFields(t, info, map[string]string{})
	for name, on := range map[string]bool{
		"is_attached": info.IsAttached(), "skills_injected": info.SkillsInjected(),
		"live_terminal": info.LiveTerminal(), "authority_actor_hidden": info.AuthorityActorHidden(),
		"cancelled_by_hidden": info.CancelledByHidden(), "recording": info.Recording(),
		"reserved_oneshot": info.ReservedOneshot(), "no_pty": info.NoPty(),
		"schedule_present": info.SchedulePresent(), "reserved=0x7f": info.Reserved() == 0x7f,
	} {
		if !on {
			t.Fatalf("fixture leaves %s unset", name)
		}
	}
	return info
}

func encodeTaskInfo(t *testing.T, info protocol.TaskInfo) []byte {
	t.Helper()
	b, err := info.EncodeCopy(nil)
	if err != nil {
		t.Fatalf("encode TaskInfo: %v", err)
	}
	return b
}

// parentRowPinSHA256 is the sha256 of the encoded reference parent row of
// populatedParentRow. It changes only when the fixture or the TaskInfo
// encoding changes, never when the redaction is reimplemented.
const parentRowPinSHA256 = "fe70e325b2c329c727ab6e855d6ca5126724b71001163aca7e2a44a2d5d49e9a"

// TestParentRowMatchesClearListReference: the parent row the list handler
// emits is the reference's, byte for byte, on a row with everything set.
func TestParentRowMatchesClearListReference(t *testing.T) {
	want := populatedParentRow(t)
	parentRowClearListReference(&want)
	wantBytes := encodeTaskInfo(t, want)
	if sum := sha256.Sum256(wantBytes); hex.EncodeToString(sum[:]) != parentRowPinSHA256 {
		t.Errorf("reference parent row sha256 = %x, pinned %s: the fixture, the TaskInfo encoding or the reference changed",
			sum, parentRowPinSHA256)
	}

	got := populatedParentRow(t)
	redactParentTaskInfo(&got)
	if gotBytes := encodeTaskInfo(t, got); string(gotBytes) != string(wantBytes) {
		t.Errorf("parent row differs from the clear-list reference:\n%s", taskInfoFieldDiff(got, want))
	}
}

// taskInfoFieldDiff names the TaskInfo struct fields that differ. Unexported
// generated fields (bit bytes, variants) cannot be Interface()d and are
// compared printed.
func taskInfoFieldDiff(got, want protocol.TaskInfo) string {
	gv, wv := reflect.ValueOf(got), reflect.ValueOf(want)
	out := ""
	for i := 0; i < gv.NumField(); i++ {
		f := gv.Type().Field(i)
		g, w := fmt.Sprintf("%+v", gv.Field(i)), fmt.Sprintf("%+v", wv.Field(i))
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

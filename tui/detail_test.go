package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// TestFormatTaskDetailCapsLine verifies the "caps:" label line is rendered
// inside the detail popup for a task with Spawn|FileRead capabilities.
func TestFormatTaskDetailCapsLine(t *testing.T) {
	var taskID protocol.TaskID
	taskID.Id[0] = 0xab
	task := protocol.TaskInfo{
		Id:           taskID,
		Status:       protocol.TaskStatus_Running,
		Kind:         protocol.TaskKind_Oneshot,
		Capabilities: protocol.Capability_Spawn | protocol.Capability_FileRead,
	}
	task.SetRepoPath([]byte("/home/user/repo"))
	task.SetPrompt([]byte("fix the bug"))

	got := formatTaskDetail(task, nil, nil, nil)

	if !strings.Contains(got, "caps:") {
		t.Errorf("expected caps: label in detail output:\n%s", got)
	}
	if !strings.Contains(got, "spawn,file_read") {
		t.Errorf("expected spawn,file_read in detail output:\n%s", got)
	}
}

// TestFormatTaskDetailActLine verifies the "act:" busy/idle badge and the
// "last output:" timestamp are rendered for a task with a live interactive
// session (LastOutputAt > 0), mirroring the task table's Act column.
func TestFormatTaskDetailActLine(t *testing.T) {
	var taskID protocol.TaskID
	taskID.Id[0] = 0xef
	task := protocol.TaskInfo{
		Id:           taskID,
		Status:       protocol.TaskStatus_Running,
		Kind:         protocol.TaskKind_Interactive,
		LastOutputAt: 1770000000000000000,
		OutputIdleMs: 500,
	}
	task.SetRepoPath([]byte("/repo"))

	got := formatTaskDetail(task, nil, nil, nil)

	if !strings.Contains(got, "act:") {
		t.Errorf("expected act: label in detail output:\n%s", got)
	}
	if !strings.Contains(got, "busy") {
		t.Errorf("expected busy badge in detail output:\n%s", got)
	}
	if !strings.Contains(got, "last output:") {
		t.Errorf("expected last output: label in detail output:\n%s", got)
	}

	task.OutputIdleMs = 10_000
	got = formatTaskDetail(task, nil, nil, nil)
	if !strings.Contains(got, "idle:10s") {
		t.Errorf("expected idle:10s badge in detail output:\n%s", got)
	}
}

// TestFormatTaskDetailNoActWithoutLiveSession verifies no act/last-output
// lines appear when the task has no live interactive session
// (LastOutputAt == 0 — the server leaves it zero for those).
func TestFormatTaskDetailNoActWithoutLiveSession(t *testing.T) {
	var taskID protocol.TaskID
	taskID.Id[0] = 0x11
	task := protocol.TaskInfo{
		Id:     taskID,
		Status: protocol.TaskStatus_Succeeded,
		Kind:   protocol.TaskKind_Oneshot,
	}
	task.SetRepoPath([]byte("/repo"))

	got := formatTaskDetail(task, nil, nil, nil)

	if strings.Contains(got, "act:") {
		t.Errorf("did not expect act: label for a task without live session:\n%s", got)
	}
	if strings.Contains(got, "last output:") {
		t.Errorf("did not expect last output: label for a task without live session:\n%s", got)
	}
}

// TestFormatTaskDetailCapsNone verifies the "caps:" line renders "none" when
// Capabilities is the zero value (Capability_None).
func TestFormatTaskDetailCapsNone(t *testing.T) {
	var taskID protocol.TaskID
	taskID.Id[0] = 0xcd
	task := protocol.TaskInfo{
		Id:     taskID,
		Status: protocol.TaskStatus_Queued,
		// Capabilities zero-value == Capability_None
	}
	task.SetRepoPath([]byte("/repo"))

	got := formatTaskDetail(task, nil, nil, nil)

	if !strings.Contains(got, "caps:") {
		t.Errorf("expected caps: label in detail output:\n%s", got)
	}
	if !strings.Contains(got, "none") {
		t.Errorf("expected none in caps line of detail output:\n%s", got)
	}
}

// The task detail popup says WHERE the assigned runner is, not only which one.
//
// This line was a dial address until identity was decoupled from the
// connection — RunnerIDToConnID(t.AssignedTo).String() — and replacing it with
// the bare opaque identity took the address away with nothing in its place, on
// the one surface that has no runner listing beside it to join against by eye.
func TestTaskDetailAssignedToNamesTheRunnerAndWhereItIs(t *testing.T) {
	identity := protocol.RunnerID{Id: [16]byte{0xA2, 0xE7, 0xFB, 0x5A}}
	task := protocol.TaskInfo{
		Status:     protocol.TaskStatus_Running,
		StartedAt:  uint64(time.Now().UnixNano()),
		AssignedTo: identity,
	}
	runner := protocol.RunnerInfo{Id: identity}
	runner.SetHostname([]byte("kvm-ebpf"))
	var cid protocol.ConnID
	cid.SetTransport([]byte("ws"))
	cid.SetIpAddr([]byte{192, 0, 2, 1})
	cid.Port = 8539
	cid.UniqueNumber = 7
	runner.Cid = cid

	body := formatTaskDetail(task, runnerIndex([]protocol.RunnerInfo{runner}), nil, nil)
	for _, want := range []string{identity.Hex(), "ws:192.0.2.1:8539-7", "kvm-ebpf"} {
		if !strings.Contains(body, want) {
			t.Errorf("detail body does not carry %q:\n%s", want, body)
		}
	}

	// A runner that has since disconnected is not in the snapshot. The identity
	// is still the right answer to "what ran this"; saying so beats a line that
	// looks truncated.
	gone := formatTaskDetail(task, runnerIndex(nil), nil, nil)
	if !strings.Contains(gone, identity.Hex()) || !strings.Contains(gone, "not connected") {
		t.Errorf("an offline runner should still be named, and said to be offline:\n%s", gone)
	}
}

// The popup says who last wrote the task's authority, in the label every
// surface shares; a pre-provenance task says unknown rather than nothing.
func TestFormatTaskDetailShowsAuthority(t *testing.T) {
	task := protocol.TaskInfo{Status: protocol.TaskStatus_Running}
	if got := formatTaskDetail(task, nil, nil, nil); !strings.Contains(got, "granter:       unknown") {
		t.Errorf("legacy task lacks authority: unknown:\n%s", got)
	}
	task.AuthoritySource = protocol.AuthoritySource_Spawn
	task.AuthorityActor.Id[0] = 0x3f
	task.AuthorityAt = 1
	task.AuthorityAgeMs = 2 * 3600 * 1000
	if got := formatTaskDetail(task, nil, nil, nil); !strings.Contains(got, "granter:       spawn@3f000000 (2h ago)") {
		t.Errorf("spawned task lacks its authority line:\n%s", got)
	}
}

// The overlap warning (grant conditions spec, § Surfaces) is a line of its own
// when the server reports one, and absent otherwise.
func TestFormatTaskDetailActionOverlap(t *testing.T) {
	task := protocol.TaskInfo{Status: protocol.TaskStatus_Running, ActionOverlap: protocol.Capability_FileWrite}
	if got := formatTaskDetail(task, nil, nil, nil); !strings.Contains(got, "warning:       warn=action_overlap:file_write") {
		t.Fatalf("detail lacks the warning:\n%s", got)
	}
	if got := formatTaskDetail(protocol.TaskInfo{}, nil, nil, nil); strings.Contains(got, "action_overlap") {
		t.Fatalf("a grant with no overlap warns:\n%s", got)
	}
}

// The runner detail names the relay of any runner that has one, not only a one-shot via
// link: a dial record's runner behind another record's runner has link dial:<record>.
func TestFormatRunnerDetailNamesTheRelayOfARelayedRecordRunner(t *testing.T) {
	r := protocol.RunnerInfo{Link: protocol.RunnerLink_DialRecord, LinkRecord: 0x3fa9c012}
	r.LinkVia.Id[0] = 0xab
	if got := formatRunnerDetail(r, nil); !strings.Contains(got, "link:          dial:3fa9c012 (relay ab000000") {
		t.Errorf("relayed record runner:\n%s", got)
	}
	direct := protocol.RunnerInfo{Link: protocol.RunnerLink_DialRecord, LinkRecord: 7}
	if got := formatRunnerDetail(direct, nil); strings.Contains(got, "relay") {
		t.Errorf("direct record runner names a relay:\n%s", got)
	}
	one := protocol.RunnerInfo{Link: protocol.RunnerLink_Via}
	one.LinkVia.Id[0] = 0xcd
	if got := formatRunnerDetail(one, nil); !strings.Contains(got, "(relay cd000000") {
		t.Errorf("one-shot via runner lost its relay:\n%s", got)
	}
}

// The detail popup says where an exec through exec_run runs for a task that
// has started a run, "unknown" included, and has no such row before one
// (exec-place spec P10).
func TestFormatTaskDetailExecRunPlace(t *testing.T) {
	for _, tc := range []struct {
		info protocol.TaskInfo
		want string
	}{
		{protocol.TaskInfo{StartedAt: 1, ExecRunPlace: protocol.ExecRunPlace_Sandbox}, "exec_run:      sandbox\n"},
		{protocol.TaskInfo{StartedAt: 1, ExecRunPlace: protocol.ExecRunPlace_Host}, "exec_run:      host\n"},
		{protocol.TaskInfo{StartedAt: 1, ExecRunPlace: protocol.ExecRunPlace_Refused}, "exec_run:      refused\n"},
		{protocol.TaskInfo{StartedAt: 1}, "exec_run:      unknown\n"},
	} {
		if got := formatTaskDetail(tc.info, nil, nil, nil); !strings.Contains(got, tc.want) {
			t.Errorf("place %v: detail lacks %q:\n%s", tc.info.ExecRunPlace, tc.want, got)
		}
	}
	if got := formatTaskDetail(protocol.TaskInfo{}, nil, nil, nil); strings.Contains(got, "exec_run:") {
		t.Errorf("a task that has started no run shows a place:\n%s", got)
	}
}

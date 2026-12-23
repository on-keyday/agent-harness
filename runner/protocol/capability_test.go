package protocol

import (
	"math/bits"
	"testing"
)

// The two issue bits are the next free ones after worktree_mode, in `all`, and
// a grant persisted as the previous `all` does not gain them (the WAL stores
// the number).
func TestIssueCapabilityBits(t *testing.T) {
	if Capability_IssueEdit != 0x800000000 || Capability_IssueDecide != 0x1000000000 {
		t.Fatalf("issue capability bits moved: edit %#x decide %#x", uint64(Capability_IssueEdit), uint64(Capability_IssueDecide))
	}
	if Capability_IssueEdit&Capability_IssueDecide != 0 {
		t.Fatal("issue_edit and issue_decide overlap")
	}
	both := Capability_IssueEdit | Capability_IssueDecide
	if Capability_All&both != both {
		t.Fatal("all does not include both issue bits; callerCaps would deny the operator")
	}
	if got := bits.Len64(uint64(Capability_All)); got != 49 {
		t.Fatalf("Capability_All uses %d bits, want 49", got)
	}
	if uint64(0x7ffffffff)&uint64(both) != 0 {
		t.Fatal("the previous all already holds an issue bit")
	}
}

func TestScheduleCapabilitySplit(t *testing.T) {
	// Persisted grants retain management access without gaining manual firing.
	if Capability_ScheduleEdit != 0x20000000 || Capability_ScheduleRun != 0x40000000 {
		t.Fatal("schedule capability bits moved")
	}
	if Capability(0x3fffffff)&Capability_ScheduleRun != 0 {
		t.Fatal("old all grants gained schedule_run")
	}
}

func TestCredentialIssueBitNotInOldAll(t *testing.T) {
	// A grant persisted as the old `all` keeps working and does not gain the
	// right to mint credentials; the WAL stores the number.
	if Capability_CredentialIssue != 0x80000000 {
		t.Fatal("credential_issue bit moved")
	}
	if uint64(0x7fffffff)&uint64(Capability_CredentialIssue) != 0 {
		t.Fatal("old all grants gained credential_issue")
	}
}

func TestCapabilityBits(t *testing.T) {
	// Formatted through uint32, never the Capability itself: Capability has a
	// String method, and fmt applies %x to the STRING for a Stringer — so
	// %#x of Capability_All printed 0x616c6c ("all" in ASCII) and hid the
	// actual value behind a plausible-looking hex number.
	if Capability_All != 0x1ffffffffffff {
		t.Fatalf("All = %#x, want 0x1ffffffffffff", uint64(Capability_All))
	}
	// runner_edit is the 49th bit (runner-roots-remote-edit spec E3). The
	// previous all lacks it.
	if Capability_RunnerEdit != 0x1000000000000 || uint64(0xffffffffffff)&uint64(Capability_RunnerEdit) != 0 {
		t.Fatalf("runner_edit = %#x", uint64(Capability_RunnerEdit))
	}
	// notify_view is the 48th bit (pubsub-authorization spec, Amendment
	// 2026-12-23). The previous all lacks it, and so does board_observe, which
	// read the notifications before.
	if Capability_NotifyView != 0x800000000000 {
		t.Fatalf("notify_view = %#x, want 0x800000000000", uint64(Capability_NotifyView))
	}
	if uint64(0x7fffffffffff)&uint64(Capability_NotifyView) != 0 {
		t.Fatal("the previous all already holds notify_view")
	}
	// forward_local_host / forward_remote_host are the 46th and 47th bits
	// (forward-place spec F2). The previous all lacks them: a grant persisted
	// as that number keeps forward_local / forward_remote, which no longer
	// leave a sandboxed task's environment, and does not gain the host.
	if Capability_ForwardLocalHost != 0x200000000000 || Capability_ForwardRemoteHost != 0x400000000000 {
		t.Fatalf("forward host bits = %#x %#x", uint64(Capability_ForwardLocalHost), uint64(Capability_ForwardRemoteHost))
	}
	if uint64(0x1fffffffffff)&uint64(Capability_ForwardLocalHost|Capability_ForwardRemoteHost) != 0 {
		t.Fatal("the previous all already holds a forward host bit")
	}
	// runner_maint is the 45th bit, after exec_host (runner-maint-bit spec M1).
	// The previous all lacks it: a grant persisted as that number keeps
	// runner_enroll, which no longer opens runner maint / update.
	if Capability_RunnerMaint != 0x100000000000 || uint64(0xfffffffffff)&uint64(Capability_RunnerMaint) != 0 {
		t.Fatalf("runner_maint = %#x", uint64(Capability_RunnerMaint))
	}
	// exec_host is the 44th bit, after server_maint (exec-place spec P1). The
	// previous all lacks it: a grant persisted as that number keeps exec_run,
	// which no longer leaves a sandboxed task's environment, and does not gain
	// the host.
	if Capability_ExecHost != 0x80000000000 || uint64(0x7ffffffffff)&uint64(Capability_ExecHost) != 0 {
		t.Fatalf("exec_host = %#x", uint64(Capability_ExecHost))
	}
	// server_maint is the 43rd bit, after workspace_edit (maintenance-operations
	// spec D9); the previous all lacks it.
	if Capability_ServerMaint != 0x40000000000 || uint64(0x3ffffffffff)&uint64(Capability_ServerMaint) != 0 {
		t.Fatalf("server_maint = %#x", uint64(Capability_ServerMaint))
	}
	// workspace_view / workspace_edit are the 41st and 42nd bits, after
	// reparent (workspace-server-copy spec W3); the previous all holds neither.
	if Capability_WorkspaceView != 0x10000000000 || Capability_WorkspaceEdit != 0x20000000000 {
		t.Fatalf("workspace bits = %#x %#x", uint64(Capability_WorkspaceView), uint64(Capability_WorkspaceEdit))
	}
	if uint64(0xffffffffff)&uint64(Capability_WorkspaceView|Capability_WorkspaceEdit) != 0 {
		t.Fatal("the previous all already holds a workspace bit")
	}
	// reparent is the 40th bit, after issue_view (task-reparent spec Amendment).
	if Capability_Reparent != 0x8000000000 {
		t.Fatalf("reparent = %#x, want 0x8000000000", uint64(Capability_Reparent))
	}
	// issue_view is the 39th bit (issue tracker Amendment 13).
	if Capability_IssueView != 0x4000000000 {
		t.Fatalf("issue_view = %#x, want 0x4000000000", uint64(Capability_IssueView))
	}
	// runner_view takes the lowest free bit: 0x400000000, the value its first
	// spec chose, is worktree_mode (runner-view spec D8).
	if Capability_RunnerView != 0x2000000000 {
		t.Fatalf("runner_view = %#x, want 0x2000000000", uint64(Capability_RunnerView))
	}
	if Capability_None != 0 {
		t.Fatalf("None = %#x, want 0", uint64(Capability_None))
	}
	// all must be exactly the OR of the individual bits.
	or := Capability_Spawn | Capability_Cancel | Capability_ExecControl |
		Capability_FileRead | Capability_FileWrite | Capability_ForwardLocal |
		Capability_ForwardRemote | Capability_Notify | Capability_Prune |
		Capability_RunnerAdmin | Capability_BoardObserve | Capability_BoardPurge |
		Capability_ExecRun | Capability_ForwardTap |
		Capability_ExecView | Capability_ExecCowrite | Capability_ExecResize |
		Capability_BoardSend | Capability_ExecTap | Capability_BoardPeer |
		Capability_Resume | Capability_ResumeExact | Capability_ForwardLink |
		Capability_ForwardLocalHost | Capability_ForwardRemoteHost | Capability_NotifyView |
		Capability_RunnerEnroll | Capability_BoardPersist | Capability_BoardMember |
		Capability_RecordDelete | Capability_RecordPersist | Capability_TranscriptRead | Capability_ScheduleEdit | Capability_ScheduleRun | Capability_CredentialIssue |
		Capability_ActionAdmin | Capability_HostLog | Capability_WorktreeMode |
		Capability_IssueEdit | Capability_IssueDecide | Capability_RunnerView |
		Capability_IssueView | Capability_Reparent |
		Capability_WorkspaceView | Capability_WorkspaceEdit | Capability_ServerMaint |
		Capability_ExecHost | Capability_RunnerMaint | Capability_RunnerEdit
	if or != Capability_All {
		t.Fatalf("OR of bits = %#x, want All = %#x", uint64(or), uint64(Capability_All))
	}
}

// forward_link is its own bit: holding both port-forward directions must not
// grant links, or every task holding them would gain one the day it landed.
func TestForwardLinkBit(t *testing.T) {
	if Capability_ForwardLink != 0x400000 {
		t.Fatalf("forward_link = %#x, want 0x400000", uint64(Capability_ForwardLink))
	}
	if (Capability_ForwardLocal|Capability_ForwardRemote)&Capability_ForwardLink != 0 {
		t.Fatal("forward_local|forward_remote includes forward_link")
	}
}

func TestRequestedCapsRoundTrip(t *testing.T) {
	in := OpenInteractiveRequest{}
	in.RequestedCaps = Capability_Spawn | Capability_FileRead // 0x9, not a single member
	b := in.MustAppend(nil)
	var out OpenInteractiveRequest
	if err := out.DecodeExact(b); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.RequestedCaps != in.RequestedCaps {
		t.Fatalf("round-trip caps = %#x, want %#x", out.RequestedCaps, in.RequestedCaps)
	}
}

func TestTaskInfoCapabilitiesRoundTrip(t *testing.T) {
	in := TaskInfo{}
	in.Capabilities = Capability_Spawn | Capability_FileRead
	b := in.MustAppend(nil)
	var out TaskInfo
	if err := out.DecodeExact(b); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Capabilities != in.Capabilities {
		t.Fatalf("round-trip Capabilities = %#x, want %#x", out.Capabilities, in.Capabilities)
	}
}

func TestResumeCapsOverrideRoundTrip(t *testing.T) {
	// override = true: bit survives encode/decode
	in := OpenInteractiveRequest{}
	in.SetResumeCapsOverride(true)
	in.RequestedCaps = Capability_Spawn
	b := in.MustAppend(nil)
	var out OpenInteractiveRequest
	if err := out.DecodeExact(b); err != nil {
		t.Fatal(err)
	}
	if !out.ResumeCapsOverride() {
		t.Fatalf("ResumeCapsOverride = false, want true")
	}

	// override = false (zero value): bit is clear after round-trip
	in2 := OpenInteractiveRequest{}
	in2.RequestedCaps = Capability_Spawn
	b2 := in2.MustAppend(nil)
	var out2 OpenInteractiveRequest
	if err := out2.DecodeExact(b2); err != nil {
		t.Fatal(err)
	}
	if out2.ResumeCapsOverride() {
		t.Fatalf("ResumeCapsOverride = true, want false")
	}
}

func TestResumeConversationRoundTrip(t *testing.T) {
	open := OpenInteractiveRequest{}
	open.SetX11Enabled(true)
	open.SetResumeCapsOverride(true)
	open.SetResumeConversation(true)
	open.SetX11(X11Forward{Display: 10})
	openBytes := open.MustAppend(nil)
	var openOut OpenInteractiveRequest
	if err := openOut.DecodeExact(openBytes); err != nil {
		t.Fatal(err)
	}
	if !openOut.X11Enabled() || !openOut.ResumeCapsOverride() || !openOut.ResumeConversation() {
		t.Fatalf("OpenInteractive flags lost: x11=%v caps=%v conversation=%v",
			openOut.X11Enabled(), openOut.ResumeCapsOverride(), openOut.ResumeConversation())
	}

	assign := AssignTaskBody{}
	assign.SetResumeConversation(true)
	assignBytes := assign.MustAppend(nil)
	var assignOut AssignTaskBody
	if err := assignOut.DecodeExact(assignBytes); err != nil {
		t.Fatal(err)
	}
	if !assignOut.ResumeConversation() {
		t.Fatalf("AssignTaskBody.ResumeConversation = false, want true")
	}

	exec := OpenExecRunnerRequest{}
	exec.SetX11Enabled(true)
	exec.SetResumeConversation(true)
	exec.SetX11(X11Forward{Display: 11})
	execBytes := exec.MustAppend(nil)
	var execOut OpenExecRunnerRequest
	if err := execOut.DecodeExact(execBytes); err != nil {
		t.Fatal(err)
	}
	if !execOut.X11Enabled() || !execOut.ResumeConversation() {
		t.Fatalf("OpenExec flags lost: x11=%v conversation=%v",
			execOut.X11Enabled(), execOut.ResumeConversation())
	}
}

// TestForwardTapBitIsInAll pins both halves of the capability change. The
// second assertion is the load-bearing one: `all` is a hand-widened literal and
// callerCaps hands operator connections Capability_All, so a literal left at
// 0xffff denies the operator its own feature.
func TestForwardTapBitIsInAll(t *testing.T) {
	if Capability_ForwardTap != 0x10000 {
		t.Fatalf("forward_tap bit moved: %#x", uint64(Capability_ForwardTap))
	}
	if Capability_All&Capability_ForwardTap == 0 {
		t.Fatal("all does not include forward_tap; callerCaps would deny the operator")
	}
	if Capability_ForwardLocal&Capability_ForwardTap != 0 {
		t.Fatal("forward_local must not overlap forward_tap")
	}
}

// TestExecTapBitIsInAll pins both halves of the capability change: the bit,
// and the widened all that callerCaps hands operator connections.
func TestExecTapBitIsInAll(t *testing.T) {
	if Capability_ExecTap != 0x40000 {
		t.Fatalf("exec_tap bit moved: %#x", uint64(Capability_ExecTap))
	}
	if Capability_All&Capability_ExecTap == 0 {
		t.Fatal("all does not include exec_tap; callerCaps would deny the operator")
	}
	if (Capability_ExecRun|Capability_ExecView)&Capability_ExecTap != 0 {
		t.Fatal("exec_run / exec_view must not overlap exec_tap")
	}
}

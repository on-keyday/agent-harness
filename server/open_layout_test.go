package server

import (
	"encoding/hex"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// The open's layout choice (roots-file spec D10, D11).

func withLayout(oi *protocol.OpenInteractiveRequest, worktree, inject *bool) *protocol.OpenInteractiveRequest {
	ext := protocol.OpenInteractiveExt{}
	if e := oi.Ext(); oi.ExtPresent() && e != nil {
		ext = *e
	}
	var l protocol.OpenLayout
	if worktree != nil {
		l.SetWorktreeSet(true)
		l.SetWorktree(*worktree)
	}
	if inject != nil {
		l.SetInjectSet(true)
		l.SetInject(*inject)
	}
	ext.SetLayoutPresent(true)
	ext.SetLayout(l)
	oi.SetExtPresent(true)
	oi.SetExt(ext)
	return oi
}

// pendingOrRecorded is the task's mode as far as the open decided it: the
// recorded one, or the choice waiting for its assignment.
func pendingNoWorktree(e TaskEntry) (bool, bool) {
	if e.Layout != nil && e.Layout.Worktree != nil {
		return !*e.Layout.Worktree, true
	}
	if e.Mode != nil {
		return e.Mode.NoWorktree, true
	}
	return false, false
}

func TestOpenLayoutWithTheBit(t *testing.T) {
	h := newTestHandler(t)
	resp := openWithCaps(h, withLayout(bgOpen("claude"), boolPtr(false), nil), protocol.Capability_All)
	if resp.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("status %v", resp.Status)
	}
	if nw, ok := pendingNoWorktree(taskOf(t, h, resp)); !ok || !nw {
		t.Fatal("the --no-worktree choice was not kept")
	}
}

func TestOpenLayoutWithoutTheBitRefused(t *testing.T) {
	h := newTestHandler(t)
	without := protocol.Capability_All &^ protocol.Capability_WorktreeMode
	if r := openWithCaps(h, withLayout(bgOpen("claude"), boolPtr(false), nil), without); r.Status != protocol.OpenInteractiveStatus_WorktreeModeNotPermitted {
		t.Fatalf("layout without worktree_mode: %v", r.Status)
	}
	if r := openWithCaps(h, withLayout(bgOpen("claude"), nil, boolPtr(true)), without); r.Status != protocol.OpenInteractiveStatus_WorktreeModeNotPermitted {
		t.Fatalf("inject choice without worktree_mode: %v", r.Status)
	}
	r := openWithCaps(h, bgOpen("claude"), without)
	if r.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("no layout without the bit: %v", r.Status)
	}
	if e := taskOf(t, h, r); e.Layout != nil {
		t.Fatalf("no layout named, yet a choice is kept: %+v", e.Layout)
	}
}

func resumeOf(id string) *protocol.OpenInteractiveRequest {
	oi := bgOpen("claude")
	raw, _ := hex.DecodeString(id)
	copy(oi.ResumeTaskId.Id[:], raw)
	return oi
}

func TestResumeSwitchingWorktreeWithConversationRefused(t *testing.T) {
	h := newTestHandler(t)
	resp := openWithCaps(h, bgOpen("claude"), protocol.Capability_All)
	id := hex.EncodeToString(resp.TaskId.Id[:])
	h.Tasks.Assign(id, rid, RunnerHost{}, "", &WorkMode{NoWorktree: false, Inject: true}, true)
	h.Tasks.Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{})

	re := withLayout(resumeOf(id), boolPtr(false), nil)
	re.SetResumeConversation(true)
	if r := openWithCaps(h, re, protocol.Capability_All); r.Status != protocol.OpenInteractiveStatus_ModeChangeWithConversation {
		t.Fatalf("switching the worktree with the conversation: %v", r.Status)
	}
	// Changing only the injection keeps the directory, so the conversation
	// can continue.
	inj := withLayout(resumeOf(id), nil, boolPtr(false))
	inj.SetResumeConversation(true)
	if r := openWithCaps(h, inj, protocol.Capability_All); r.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("an inject-only change with the conversation: %v", r.Status)
	}
	h.Tasks.Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{})
	// Without the conversation the switch is taken.
	if r := openWithCaps(h, withLayout(resumeOf(id), boolPtr(false), nil), protocol.Capability_All); r.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("switching without the conversation: %v", r.Status)
	}
	if nw, ok := pendingNoWorktree(taskOf(t, h, protocol.OpenInteractiveResponse{TaskId: resp.TaskId})); !ok || !nw {
		t.Fatal("the resume's switch was not kept")
	}
}

func TestScheduleLayoutNeedsTheBitAndIsStored(t *testing.T) {
	e := newSchedEnv(t)
	conn, _ := e.agent(t, authority.Grant{Caps: protocol.Capability_ScheduleEdit | protocol.Capability_Spawn | protocol.Capability_FileRead,
		Scope: authority.Scope{Base: protocol.ScopeBase_Subtree}, DelegateCaps: protocol.Capability_All,
		DelegateScope: authority.Scope{Base: protocol.ScopeBase_Subtree}})
	sp := createSpec()
	var l protocol.OpenLayout
	l.SetWorktreeSet(true)
	sp.SetLayoutPresent(true)
	sp.SetLayout(l)
	if r := e.create(t, e.connIDOf(conn), sp, "go"); r.Status != protocol.ScheduleStatus_WorktreeModeNotPermitted {
		t.Fatalf("layout without worktree_mode: %v", r.Status)
	}
	// The operator's edit of a stored schedule keeps the choice (a create
	// would need a runner for its repo, which this env has none of).
	sc := e.seed(t, 3, protocol.ScheduleTaskState_Unbound, "", "")
	esp := &protocol.ScheduleSpec{}
	esp.SetLayoutPresent(true)
	esp.SetLayout(l)
	if r := e.edit(t, objproto.ConnectionID{}, sc.ID, esp, ""); r.Status != protocol.ScheduleStatus_Ok {
		t.Fatalf("operator edit: %v", r.Status)
	}
	got, _ := e.store.Get(sc.ID)
	if got.Run.Layout == nil || got.Run.Layout.Worktree == nil || *got.Run.Layout.Worktree {
		t.Fatalf("stored layout %+v, want --no-worktree", got.Run.Layout)
	}
	// schedule show reports it, so a reader can tell what each firing runs.
	op := schedOpConn(e.h)
	r := e.call(t, op, protocol.TaskControlKind_ScheduleShow, sc.ID)
	var d protocol.ScheduleDetail
	op.streamBody(t, r.StreamId, &d)
	if dl := d.Layout(); !d.LayoutPresent() || dl == nil || !dl.WorktreeSet() || dl.Worktree() || dl.InjectSet() {
		t.Fatalf("detail layout %+v present %v", dl, d.LayoutPresent())
	}
}

// An edit naming one half keeps the other stored half.
func TestScheduleEditLayoutOverlays(t *testing.T) {
	e := newSchedEnv(t)
	sc := e.seed(t, 3, protocol.ScheduleTaskState_Unbound, "", "")
	edit := func(worktree, inject *bool) {
		var l protocol.OpenLayout
		if worktree != nil {
			l.SetWorktreeSet(true)
			l.SetWorktree(*worktree)
		}
		if inject != nil {
			l.SetInjectSet(true)
			l.SetInject(*inject)
		}
		sp := &protocol.ScheduleSpec{}
		sp.SetLayoutPresent(true)
		sp.SetLayout(l)
		if r := e.edit(t, objproto.ConnectionID{}, sc.ID, sp, ""); r.Status != protocol.ScheduleStatus_Ok {
			t.Fatalf("edit: %v", r.Status)
		}
	}
	edit(boolPtr(false), nil)
	edit(nil, boolPtr(false))
	got, _ := e.store.Get(sc.ID)
	if l := got.Run.Layout; l == nil || l.Worktree == nil || *l.Worktree || l.Inject == nil || *l.Inject {
		t.Fatalf("stored layout %+v, want no worktree and no inject", l)
	}
}

func TestScheduleDetailWithoutLayout(t *testing.T) {
	e := newSchedEnv(t)
	sc := e.seed(t, 3, protocol.ScheduleTaskState_Unbound, "", "")
	op := schedOpConn(e.h)
	r := e.call(t, op, protocol.TaskControlKind_ScheduleShow, sc.ID)
	var d protocol.ScheduleDetail
	op.streamBody(t, r.StreamId, &d)
	if d.LayoutPresent() {
		t.Fatal("a schedule with no choice reports one")
	}
}

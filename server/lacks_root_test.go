package server

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// cloudVM registers a runner on host cloud-vm serving only /cloud/agent-repo:
// a clone of /x/repo at another path, which G9 does not let it serve.
func cloudVM(h *TaskHandler) {
	now := time.Now()
	h.Registry.Add(&RunnerEntry{ID: tcid("C"), Identity: testRunnerID("C"), Hostname: "cloud-vm", AllowedRoots: []string{"/cloud/agent-repo"},
		AgentProfiles: []string{"claude"}, OneshotSessions: true, MaxTasks: 1, ActiveTasks: map[string]struct{}{},
		ConnectedAt: now, LastTaskActivity: now, Conn: stubConn{}})
}

func hostSel(t *testing.T, name string) protocol.RunnerSelector {
	t.Helper()
	sel := protocol.RunnerSelector{Kind: protocol.RunnerSelectorKind_ByHostname}
	sel.SetHostname(mustHostname(t, name))
	return sel
}

// A pin to a connected runner that does not serve the repo is refused as
// that, naming the runner by the pin and, for an operator, its roots — not as
// "the specified runner was not found".
func TestOpenPinnedToRunnerWithoutTheRepoSaysSo(t *testing.T) {
	h := newTestHandler(t)
	cloudVM(h)
	req := &protocol.OpenInteractiveRequest{Selector: hostSel(t, "cloud-vm"), Kind: protocol.TaskKind_Interactive}
	req.SetRepoPath([]byte("/x/repo"))

	p := pOf(h, objproto.ConnectionID{})
	resp, _ := h.handleOpenInteractive(p, p.Held(), nil, req, protocol.CallerOf(protocol.CallerKind_Unspecified), "")
	if resp.Status != protocol.OpenInteractiveStatus_PinnedLacksRoot {
		t.Fatalf("status=%v want PinnedLacksRoot", resp.Status)
	}
	want := "runner cloud-vm is connected but does not serve /x/repo (its roots: /cloud/agent-repo)"
	if got := string(resp.ErrorMsg); got != want {
		t.Fatalf("error_msg=%q\nwant      %q", got, want)
	}

	// A host no runner has stays pinned_not_found.
	req.Selector = hostSel(t, "raspi")
	if resp, _ := h.handleOpenInteractive(p, p.Held(), nil, req, protocol.CallerOf(protocol.CallerKind_Unspecified), ""); resp.Status != protocol.OpenInteractiveStatus_PinnedNotFound {
		t.Fatalf("absent host: status=%v want PinnedNotFound", resp.Status)
	}
}

// The roots are the operator's runner topology (I2): a caller that does not
// see every runner gets the refusal without them.
func TestLacksRootRefusalHidesRootsFromAConfinedCaller(t *testing.T) {
	h := newTestHandler(t)
	cloudVM(h)
	aHex := h.Tasks.Create("/x/repo", "A", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: authority.Scope{}}, "")
	cid := objproto.MustParseConnectionID("ws:127.0.0.1:9811-1")
	h.recordIdentity(cid, h.connGenOf(cid), gate.TaskIdentity(hexToTaskID(t, aHex), [32]byte{}))
	p := pOf(h, cid)
	if v, _ := p.Listing(); v.All() {
		t.Fatal("setup: the task's principal sees every task")
	}
	msg, ok := h.lacksRootRefusal(p, hostSel(t, "cloud-vm"), "/x/repo", placedTask{})
	if !ok || msg != "runner cloud-vm is connected but does not serve /x/repo" {
		t.Fatalf("refusal (%v) %q", ok, msg)
	}
	if strings.Contains(msg, "/cloud/agent-repo") {
		t.Fatalf("roots leaked: %q", msg)
	}
}

// A queued background task pinned to such a runner waits lacks_root, and the
// listing carries the selector that reason names.
func TestBackgroundPinnedToRunnerWithoutTheRepoWaitsLacksRoot(t *testing.T) {
	h := newTestHandler(t)
	cloudVM(h)
	oi := bgOpen("claude")
	oi.Selector = hostSel(t, "cloud-vm")
	oi.SetRepoPath([]byte("/x/repo"))
	resp := openBG(h, oi, "p")
	if resp.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("open: %v %q", resp.Status, resp.ErrorMsg)
	}
	id := hex.EncodeToString(resp.TaskId.Id[:])
	if w := waitReasonOf(t, h, id); w != protocol.WaitReason_LacksRoot {
		t.Fatalf("wait reason %v want LacksRoot", w)
	}

	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9812-1"), nextSendStreamID: 10}
	recordOperator(h, conn.ConnectionID())
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(defaultListQuery())
	h.Handle(conn, encodeTaskControlRequest(t, req))
	if len(conn.sendStreams) != 1 {
		t.Fatalf("send streams %d", len(conn.sendStreams))
	}
	body := decodeListBody(t, conn.sendStreams[0].bytes)
	for _, ti := range body.Tasks {
		if hex.EncodeToString(ti.Id.Id[:]) != id {
			continue
		}
		sel := ti.WaitSelector()
		if ti.WaitReason != protocol.WaitReason_LacksRoot || sel == nil || sel.Target() != "cloud-vm" {
			t.Fatalf("row wait=%v selector=%+v", ti.WaitReason, sel)
		}
		return
	}
	t.Fatalf("task %s not listed", id)
}

// A schedule naming such a runner is refused with the same sentence; the any
// selector named no runner and keeps "no connected runner serves".
func TestScheduleOnRunnerWithoutTheRepoSaysSo(t *testing.T) {
	e := newSchedEnv(t)
	cloudVM(e.h)
	sp := createSpec()
	if r := e.create(t, objproto.ConnectionID{}, sp, "go"); r.Status != protocol.ScheduleStatus_NoCandidate || string(r.Message) != "no connected runner serves /r" {
		t.Fatalf("any: %v %q", r.Status, r.Message)
	}
	sp.SetSelectorPresent(true)
	sp.SetSelector(hostSel(t, "cloud-vm"))
	r := e.create(t, objproto.ConnectionID{}, sp, "go")
	if want := "runner cloud-vm is connected but does not serve /r (its roots: /cloud/agent-repo)"; r.Status != protocol.ScheduleStatus_NoCandidate || string(r.Message) != want {
		t.Fatalf("pinned: %v %q\nwant %q", r.Status, r.Message, want)
	}
}

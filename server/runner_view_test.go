package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// The answers of runner-view spec §5.2 other than ls's RUNNERS
// (TestListRunnersFollowRunnerView), the ambiguous open's candidates
// (TestAuthzFindingF4CandidateMetadata) and the wait reason
// (TestAuthzFindingF5WaitReasonWithoutRunnerList), each asked of the four
// callers the spec names: the operator, a subtree task without the bit, a
// global-visibility task without it, and a subtree task with it.

type runnerViewCaller struct {
	name   string
	cid    objproto.ConnectionID
	sees   bool // runner_view (or the operator)
	global bool // global visibility of tasks
}

// runnerViewCallers records the four callers on h, each task holding extra
// besides what its case adds.
func runnerViewCallers(t *testing.T, h *TaskHandler, port string, extra protocol.Capability) []runnerViewCaller {
	t.Helper()
	task := func(n string, caps protocol.Capability, scope authority.Scope) objproto.ConnectionID {
		id := h.Tasks.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent),
			protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: caps | extra, Scope: scope}, "")
		cid := objproto.MustParseConnectionID("ws:127.0.0.1:" + port + "-" + n)
		h.recordIdentity(cid, h.connGenOf(cid), gate.TaskIdentity(hexToTaskID(t, id), [32]byte{}))
		return cid
	}
	op := objproto.MustParseConnectionID("ws:127.0.0.1:" + port + "-1")
	recordOperator(h, op)
	global := authority.Scope{Base: protocol.ScopeBase_None, VisBasePresent: true, VisBase: protocol.ScopeBase_Global}
	return []runnerViewCaller{
		{"operator", op, true, true},
		{"subtree task without runner_view", task("2", protocol.Capability_Spawn, authority.Scope{}), false, false},
		{"global-visibility task without runner_view", task("3", protocol.Capability_Spawn, global), false, true},
		{"subtree task with runner_view", task("4", protocol.Capability_Spawn|protocol.Capability_RunnerView, authority.Scope{}), true, false},
	}
}

// runners.status goes to whom ls shows runners; notifications go to the
// operator and to notify_view, not to runner_view or a global visibility rank
// (read_is_not_visibility_test.go).
func TestRunnersStatusFollowsRunnerView(t *testing.T) {
	s := makeTestServer(t)
	for _, c := range runnerViewCallers(t, s.taskHandler, "9301", 0) {
		if got := s.seesRunner(c.cid, nil); got != c.sees {
			t.Errorf("%s: runners.status delivered=%v, want %v", c.name, got, c.sees)
		}
		if got, want := s.notifyView(c.cid).Held(), c.name == "operator"; got != want {
			t.Errorf("%s (global visibility=%v): notifications delivered=%v, want %v", c.name, c.global, got, want)
		}
	}
}

// A runner's row of conns and conns.status follows runner_view; a row with no
// principal task keeps following task visibility. The server's trsf rows are
// connInfoFor's decision too (trsfConnStates); the fakes here carry no
// transport to sample.
func TestConnRowsOfRunnersFollowRunnerView(t *testing.T) {
	s := makeTestServer(t)
	now := time.Now()
	runnerCID := addActiveConn(s, "ws:127.0.0.1:9310-1", now)
	s.registry.Add(&RunnerEntry{ID: runnerCID, Identity: testRunnerID("R"), Hostname: "runner-host", AllowedRoots: []string{"/repo"},
		MaxTasks: 1, ActiveTasks: map[string]struct{}{}, ConnectedAt: now, LastTaskActivity: now, Conn: stubConn{}})
	cliCID := addActiveConn(s, "ws:127.0.0.1:9310-2", now)
	s.taskHandler.callers = map[objproto.ConnectionID]protocol.Caller{cliCID: protocol.OperatorOn(protocol.ClientSurface_Cli)}

	var sc, cli streamingConn
	s.activeConnsMu.Lock()
	sc, cli = s.activeConns[runnerCID], s.activeConns[cliCID]
	s.activeConnsMu.Unlock()

	for _, c := range runnerViewCallers(t, s.taskHandler, "9311", 0) {
		p := pOf(s.taskHandler, c.cid)
		if got := s.connInfoFor(sc, connViewOf(p)) != nil; got != c.sees {
			t.Errorf("%s: runner row shown=%v, want %v", c.name, got, c.sees)
		}
		if got := s.connEventVisibleTo(c.cid, sc); got != c.sees {
			t.Errorf("%s: conns.status runner event delivered=%v, want %v", c.name, got, c.sees)
		}
		// A CLI connection has no principal task: shown with a global view
		// of tasks only, whatever runner_view says.
		if got := s.connInfoFor(cli, connViewOf(p)) != nil; got != c.global {
			t.Errorf("%s: cli row shown=%v, want %v", c.name, got, c.global)
		}
	}
}

// Asking a runner for its own trsf state needs the global view of tasks AND
// runner_view.
func TestRunnerTrsfStateNeedsRunnerView(t *testing.T) {
	h := newTestHandler(t)
	for _, c := range runnerViewCallers(t, h, "9320", 0) {
		asked := false
		h.RunnerTrsfStateFn = func(context.Context, protocol.ConnID) ([]protocol.TrsfConnState, int64, error) {
			asked = true
			return nil, 0, nil
		}
		conn := &fakeConn{id: c.cid}
		h.Handle(conn, trsfRequest(t, protocol.TrsfTarget_Runner, protocol.ConnID{}))
		if want := c.global && c.sees; asked != want {
			t.Errorf("%s: runner asked=%v, want %v", c.name, asked, want)
		}
		if !asked {
			resp := lastTaskControlResponse(t, conn)
			if got := resp.TrsfState(); got == nil || got.Status != protocol.TrsfStateStatus_NotPermitted {
				t.Errorf("%s: status = %+v, want not_permitted", c.name, got)
			}
		}
	}
}

// A runner's process log needs host_log and runner_view; without the second
// the runner reads as unknown.
func TestRunnerHostLogNeedsRunnerView(t *testing.T) {
	h := newTestHandler(t)
	h.Registry.Add(&RunnerEntry{ID: tcid("R"), Identity: testRunnerID("R"), Hostname: "h", MaxTasks: 1, ActiveTasks: map[string]struct{}{}, Conn: stubConn{}})
	for _, c := range runnerViewCallers(t, h, "9330", protocol.Capability_HostLog) {
		_, ans := h.runnerForHostLog(pOf(h, c.cid), testRunnerID("R"))
		ok := ans == ReadOwn || ans == ReadOther
		if ok != c.sees {
			t.Errorf("%s: runner found for host log=%v, want %v", c.name, ok, c.sees)
		}
	}
}

// pinned_lacks_root lists the runners' roots to whom runner_view shows them.
func TestLacksRootRefusalRootsFollowRunnerView(t *testing.T) {
	h := newTestHandler(t)
	cloudVM(h)
	for _, c := range runnerViewCallers(t, h, "9340", 0) {
		msg, ok := h.lacksRootRefusal(pOf(h, c.cid), hostSel(t, "cloud-vm"), "/x/repo", placedTask{})
		if !ok {
			t.Fatalf("%s: no refusal", c.name)
		}
		if got := strings.Contains(msg, "/cloud/agent-repo"); got != c.sees {
			t.Errorf("%s: roots in %q = %v, want %v", c.name, msg, got, c.sees)
		}
	}
}

// One runner offering two profiles, no --agent: a caller without runner_view
// is told the profile names and nothing about the runner; naming one opens.
// A holder of the bit gets the picker.
func TestProfileAmbiguityWithoutRunnerView(t *testing.T) {
	h := newTestHandler(t)
	h.Registry.Add(&RunnerEntry{ID: tcid("P"), Identity: testRunnerID("P"), Hostname: "private-host", AllowedRoots: []string{"/private/repo"},
		AgentProfiles: []string{"codex", "claude"}, MaxTasks: 4, ActiveTasks: map[string]struct{}{}, Conn: newOpenableConn(t)})
	open := func(cid objproto.ConnectionID, agent string) (protocol.OpenInteractiveResponse, *protocol.RunnerCandidatesBody) {
		r := protocol.OpenInteractiveRequest{Kind: protocol.TaskKind_Interactive}
		r.SetRepoPath([]byte("/private/repo"))
		r.SetDetached(true)
		r.SetAgentProfile([]byte(agent))
		p := pOf(h, cid)
		return h.handleOpenInteractive(p, p.Held(), &fakeConn{id: cid, nextSendStreamID: 10}, &r, protocol.CallerOf(protocol.CallerKind_Agent), "")
	}
	for _, c := range runnerViewCallers(t, h, "9350", 0) {
		resp, body := open(c.cid, "")
		if c.sees {
			if resp.Status != protocol.OpenInteractiveStatus_AmbiguousRunner || body == nil {
				t.Errorf("%s: %v, want ambiguous_runner with candidates", c.name, resp.Status)
			}
			continue
		}
		if resp.Status != protocol.OpenInteractiveStatus_ProfileRequired || body != nil {
			t.Fatalf("%s: %v body=%v, want profile_required and no body", c.name, resp.Status, body)
		}
		msg := string(resp.ErrorMsg)
		if !strings.Contains(msg, "(claude, codex)") {
			t.Errorf("%s: message %q does not list the profiles sorted", c.name, msg)
		}
		for _, leak := range []string{"private-host", "/private/repo"} {
			if strings.Contains(msg, leak) {
				t.Errorf("%s: message names %q: %s", c.name, leak, msg)
			}
		}
		if resp, _ := open(c.cid, "claude"); resp.Status != protocol.OpenInteractiveStatus_Ok {
			t.Errorf("%s: with --agent: %v %q, want ok", c.name, resp.Status, resp.ErrorMsg)
		}
	}
}

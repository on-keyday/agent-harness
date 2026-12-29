package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

func runnerAgentsMsg(bin string, names []string, isolated bool, errText string) *protocol.RunnerMessage {
	var a protocol.RunnerAgents
	a.SetAgentBin([]byte(bin))
	ps := make([]protocol.AgentProfileName, len(names))
	for i, n := range names {
		ps[i].SetName([]byte(n))
	}
	a.SetAgentProfiles(ps)
	a.SetIsolatedState(isolated)
	if errText != "" {
		a.SetErrorPresent(true)
		a.SetError([]byte(errText))
	}
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_RunnerAgents}
	m.SetRunnerAgents(a)
	return m
}

// Agents-reload spec §5.4: runner_agents replaces the agents, the default, the
// isolated-state bit and the reason, and nothing else.
func TestRunnerAgentsReplacesEntry(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 2)
	r.send(t, runnerConfigMsg([]string{"/a"}, []protocol.TaskWorkMode{workMode(false, true)}, 2, "roots bad"))
	r.h.Registry.BindTask(r.conn.id, "t1")
	changes, updates := r.changes, len(r.updated)
	e := r.send(t, runnerAgentsMsg("codex", []string{"codex", "pi"}, true, "bad edit"))
	if !slices.Equal(e.AgentProfiles, []string{"codex", "pi"}) || e.AgentBin != "codex" || !e.IsolatedState || e.AgentsFileError != "bad edit" {
		t.Fatalf("entry %+v", e)
	}
	if _, ok := e.ActiveTasks["t1"]; !ok || e.MaxTasks != 2 || e.RootsFileError != "roots bad" || len(e.AllowedRoots) != 1 {
		t.Fatalf("something else changed: %+v", e)
	}
	if r.changes == changes || len(r.updated) != updates+1 {
		t.Fatalf("OnChange %d→%d, updates %d→%d", changes, r.changes, updates, len(r.updated))
	}
	if info := toRunnerInfo(e); !info.AgentsFileErrorPresent() || string(*info.AgentsFileError()) != "bad edit" || !info.RootsFileErrorPresent() {
		t.Fatal("the reason is not in the listing")
	}
	e = r.send(t, runnerAgentsMsg("claude", []string{"claude"}, false, ""))
	if info := toRunnerInfo(e); info.AgentsFileErrorPresent() || e.IsolatedState {
		t.Fatalf("not cleared: %+v", e)
	}
	// A roots reread keeps the agents.
	if e := r.send(t, runnerConfigMsg([]string{"/b"}, []protocol.TaskWorkMode{workMode(false, true)}, 2, "")); !slices.Equal(e.AgentProfiles, []string{"claude"}) {
		t.Fatalf("agents after a roots reread: %v", e.AgentProfiles)
	}
}

// An open naming a removed agent is refused by its name; one that is offered
// is not.
func TestOpenOfARemovedAgentNamesIt(t *testing.T) {
	r := newReloadRig(t, []string{"/x/repo"}, 4)
	p := pOf(r.h, objproto.ConnectionID{})
	open := func(agent string) protocol.OpenInteractiveResponse {
		req := &protocol.OpenInteractiveRequest{Kind: protocol.TaskKind_Interactive}
		req.SetRepoPath([]byte("/x/repo"))
		req.SetAgentProfile([]byte(agent))
		resp, _ := r.h.handleOpenInteractive(p, p.Held(), nil, req, protocol.CallerOf(protocol.CallerKind_Unspecified), "")
		return resp
	}
	r.send(t, runnerAgentsMsg("claude", []string{"claude", "codex"}, false, ""))
	if resp := open("codex"); resp.Status == protocol.OpenInteractiveStatus_ProfileUnavailable {
		t.Fatalf("control: %v %q", resp.Status, resp.ErrorMsg)
	}
	r.send(t, runnerAgentsMsg("claude", []string{"claude", "pi"}, false, ""))
	want := `agent profile "codex" is advertised by no runner this start can use in repo "/x/repo" (they offer: claude, pi)`
	if resp := open("codex"); resp.Status != protocol.OpenInteractiveStatus_ProfileUnavailable || string(resp.ErrorMsg) != want {
		t.Fatalf("%v %q\nwant %q", resp.Status, resp.ErrorMsg, want)
	}
	oi := bgOpen("codex")
	oi.SetRepoPath([]byte("/x/repo"))
	if resp := openBG(r.h, oi, "p"); resp.Status != protocol.OpenInteractiveStatus_ProfileUnavailable || string(resp.ErrorMsg) != want {
		t.Fatalf("background: %v %q", resp.Status, resp.ErrorMsg)
	}
}

// The offered agents are told only to a caller shown every runner they are
// from, and never past the one datagram the answer has.
func TestProfileUnavailableTextBounds(t *testing.T) {
	h := newTestHandler(t)
	cloudVM(h)
	cands := h.Registry.Candidates("/cloud/agent-repo", protocol.RunnerSelector{}, placedTask{})
	if got := profileUnavailableText(operatorRunnerView(h), "x", "/cloud/agent-repo", cands); !strings.HasSuffix(got, "(they offer: claude)") {
		t.Fatalf("operator: %q", got)
	}
	if got := profileUnavailableText(taskView(t, h), "x", "/cloud/agent-repo", cands); strings.Contains(got, "claude") || !strings.Contains(got, `"x"`) {
		t.Fatalf("a caller not shown the runner: %q", got)
	}
	cands[0].AgentProfiles = []string{strings.Repeat("é", 120), strings.Repeat("b", 250), "c"}
	if got := profileUnavailableText(operatorRunnerView(h), "x", "/r", cands); len(got) > maxOfferedText+120 || !strings.Contains(got, "…") {
		t.Fatalf("%d bytes: %q", len(got), got)
	}
}

// taskView is the runner view of a task's principal, which is shown no runner.
func taskView(t *testing.T, h *TaskHandler) gate.RunnerView {
	t.Helper()
	id := h.Tasks.Create("/x/repo", "A", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: authority.Scope{}}, "")
	cid := objproto.MustParseConnectionID("ws:127.0.0.1:9811-1")
	h.recordIdentity(cid, h.connGenOf(cid), gate.TaskIdentity(hexToTaskID(t, id), [32]byte{}))
	return pOf(h, cid).RunnerView()
}

// A queued task whose agent was removed waits lacks_agent and is placed when
// it is offered again (A17).
func TestQueuedTaskWaitsForItsAgent(t *testing.T) {
	r := newReloadRig(t, []string{"/x/repo"}, 1)
	r.send(t, runnerAgentsMsg("claude", []string{"claude", "codex"}, false, ""))
	r.h.Registry.BindTask(r.conn.id, "t1") // the one slot
	oi := bgOpen("codex")
	oi.SetRepoPath([]byte("/x/repo"))
	resp := openBG(r.h, oi, "p")
	if resp.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("open: %v %q", resp.Status, resp.ErrorMsg)
	}
	id := taskOf(t, r.h, resp).ID
	if w := waitReasonOf(t, r.h, id); w != protocol.WaitReason_AllBusy {
		t.Fatalf("control: %v", w)
	}
	r.send(t, runnerAgentsMsg("claude", []string{"claude"}, false, ""))
	if w := waitReasonOf(t, r.h, id); w != protocol.WaitReason_LacksAgent {
		t.Fatalf("agent removed: %v", w)
	}
	e, _ := r.h.Tasks.Get(id)
	if w := r.h.waitReasonFor(taskView(t, r.h), e); w == protocol.WaitReason_LacksAgent {
		t.Fatal("told to a caller not shown the runner")
	}
	if e.Status != protocol.TaskStatus_Queued {
		t.Fatalf("status %v", e.Status)
	}
	r.send(t, runnerAgentsMsg("claude", []string{"claude", "codex"}, false, ""))
	if w := waitReasonOf(t, r.h, id); w != protocol.WaitReason_AllBusy {
		t.Fatalf("agent back: %v", w)
	}
	// No runner with the repo at all is still no_candidate.
	r.send(t, runnerConfigMsg([]string{"/other"}, []protocol.TaskWorkMode{workMode(false, true)}, 1, ""))
	if w := waitReasonOf(t, r.h, id); w != protocol.WaitReason_NoCandidate {
		t.Fatalf("repo gone: %v", w)
	}
}

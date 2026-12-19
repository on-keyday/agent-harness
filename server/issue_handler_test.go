package server

import (
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
	trsf "github.com/on-keyday/objtrsf/trsf"
)

// issueEnv is a TaskHandler wired to a memory issue store and a fake Decide,
// so the verbs are tested without a Server (decideIssue has its own tests).
type issueEnv struct {
	h     *TaskHandler
	store *IssueStore
	rt    issueRuntime

	mu      sync.Mutex
	decided []IssueDecideInput
	changed []string
}

func newIssueEnv(t *testing.T) *issueEnv {
	t.Helper()
	st, err := LoadIssueStore("")
	if err != nil {
		t.Fatal(err)
	}
	e := &issueEnv{h: newTestHandler(t), store: st}
	e.h.Issues = &IssueOps{
		Store: st, Lock: e.rt.lock, Now: func() time.Time { return issueNow }, Ready: func() bool { return true },
		OnChanged: func(id string) { e.mu.Lock(); e.changed = append(e.changed, id); e.mu.Unlock() },
		Decide: func(id string, in IssueDecideInput) (string, protocol.IssueStatus, string) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.decided = append(e.decided, in)
			return newTaskID(), protocol.IssueStatus_Ok, ""
		},
	}
	return e
}

var issueConnSeq atomic.Int32

const (
	issueEditBit   = protocol.Capability_IssueEdit
	issueAgentCaps = protocol.Capability_IssueEdit | protocol.Capability_IssueDecide | protocol.Capability_Spawn
	issueBodyID    = 5 // the stream id every test's request names for its body
)

// agent makes a task holding caps (a subtree scope) under parent ("" = none) and
// a connection whose principal it is.
func (e *issueEnv) agent(t *testing.T, caps protocol.Capability, parent string) (*fakeConn, string) {
	t.Helper()
	return e.agentScoped(t, caps, authority.DefaultScope(), parent)
}

// agentScoped is agent with a grant whose scope is scope: the visibility rank
// and the per-bit overrides an operator writes with --scope / --scope-for.
func (e *issueEnv) agentScoped(t *testing.T, caps protocol.Capability, scope authority.Scope, parent string) (*fakeConn, string) {
	t.Helper()
	id := e.h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.ClientKind_Agent, taskIDFromHex(parent), "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: caps, Scope: scope, DelegateCaps: protocol.Capability_All,
			DelegateScope: authority.DefaultScope()}, "claude")
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:98" + strconv.Itoa(int(issueConnSeq.Add(1))) + "-1"), autoSendStreams: true}
	e.h.clientKindsMu.Lock()
	if e.h.clientKinds == nil {
		e.h.clientKinds = map[objproto.ConnectionID]protocol.ClientKind{}
	}
	e.h.clientKinds[conn.ConnectionID()] = protocol.ClientKind_Agent
	e.h.clientKindsMu.Unlock()
	e.h.recordIdentity(conn.ConnectionID(), e.h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, id), [32]byte{}))
	return conn, id
}

func (e *issueEnv) operator() *fakeConn {
	c := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9170-1"), autoSendStreams: true}
	recordOperator(e.h, c.ConnectionID())
	return c
}

func issueBody(title, body, key, text string, proposals ...string) *protocol.IssueBody {
	var b protocol.IssueBody
	if title != "" {
		b.SetTitlePresent(true)
		b.SetTitle([]byte(title))
	}
	if body != "" {
		b.SetBodyPresent(true)
		b.SetBody([]byte(body))
	}
	if key != "" {
		b.SetKeyPresent(true)
		b.SetKey([]byte(key))
	}
	if text != "" {
		b.SetTextPresent(true)
		b.SetText([]byte(text))
	}
	ps := make([]protocol.IssueText, len(proposals))
	for i, p := range proposals {
		ps[i].SetText([]byte(p))
	}
	b.SetProposals(ps)
	return &b
}

func issueIDOf(t *testing.T, id string) protocol.IssueID {
	t.Helper()
	raw, err := hex.DecodeString(id)
	if err != nil || len(raw) != 16 {
		t.Fatalf("bad issue id %q", id)
	}
	var out protocol.IssueID
	copy(out.Id[:], raw)
	return out
}

func issueHex(id protocol.IssueID) string { return hex.EncodeToString(id.Id[:]) }

// send dispatches one request through the handler as the real path does, with
// body (if any) readable on stream issueBodyID, and returns the response it
// waited for: a body stream is read off the receive loop, so the answer may
// come after Handle returns.
func (e *issueEnv) send(t *testing.T, conn *fakeConn, kind protocol.TaskControlKind, fill func(*protocol.TaskControlRequest), body *protocol.IssueBody) protocol.TaskControlResponse {
	t.Helper()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: kind, RequestId: 31}}
	fill(req)
	streams := map[trsf.StreamID]trsf.ReceiveStream{}
	if body != nil {
		streams[issueBodyID] = &fakeRecv{data: body.MustAppend(nil)}
	}
	before := len(conn.Sent())
	e.h.Handle(gcConn{fakeConn: conn, streams: streams}, encodeTaskControlRequest(t, req))
	deadline := time.Now().Add(3 * time.Second)
	for len(conn.Sent()) == before {
		if time.Now().After(deadline) {
			t.Fatalf("%v: no response", kind)
		}
		time.Sleep(time.Millisecond)
	}
	return lastTaskControlResponse(t, conn)
}

func issueResp(t *testing.T, resp protocol.TaskControlResponse) protocol.IssueResponse {
	t.Helper()
	var r *protocol.IssueResponse
	switch resp.Kind {
	case protocol.TaskControlKind_IssueNew:
		r = resp.IssueNew()
	case protocol.TaskControlKind_IssueEdit:
		r = resp.IssueEdit()
	case protocol.TaskControlKind_IssuePropose:
		r = resp.IssuePropose()
	case protocol.TaskControlKind_IssueDecide:
		r = resp.IssueDecide()
	case protocol.TaskControlKind_IssueClose:
		r = resp.IssueClose()
	case protocol.TaskControlKind_IssueReopen:
		r = resp.IssueReopen()
	case protocol.TaskControlKind_IssueRm:
		r = resp.IssueRm()
	case protocol.TaskControlKind_IssueArchive:
		r = resp.IssueArchive()
	case protocol.TaskControlKind_IssueUnarchive:
		r = resp.IssueUnarchive()
	case protocol.TaskControlKind_IssueList:
		r = resp.IssueList()
	case protocol.TaskControlKind_IssueShow:
		r = resp.IssueShow()
	case protocol.TaskControlKind_IssueStats:
		r = resp.IssueStats()
	}
	if r == nil {
		t.Fatalf("no issue response in %+v (kind %v)", resp, resp.Kind)
	}
	return *r
}

func (e *issueEnv) newIssue(t *testing.T, conn *fakeConn, title, body, key string, proposals ...string) protocol.IssueResponse {
	t.Helper()
	req := protocol.IssueNewRequest{BodyStreamId: issueBodyID}
	req.SetRepoPresent(true)
	req.SetRepoPath([]byte("/r"))
	return issueResp(t, e.send(t, conn, protocol.TaskControlKind_IssueNew, func(r *protocol.TaskControlRequest) { r.SetIssueNew(req) },
		issueBody(title, body, key, "", proposals...)))
}

func (e *issueEnv) byID(t *testing.T, conn *fakeConn, kind protocol.TaskControlKind, id string) protocol.TaskControlResponse {
	t.Helper()
	return e.send(t, conn, kind, func(r *protocol.TaskControlRequest) {
		req := protocol.IssueIDRequest{Id: issueIDOf(t, id)}
		switch kind {
		case protocol.TaskControlKind_IssueClose:
			r.SetIssueClose(req)
		case protocol.TaskControlKind_IssueReopen:
			r.SetIssueReopen(req)
		case protocol.TaskControlKind_IssueRm:
			r.SetIssueRm(req)
		case protocol.TaskControlKind_IssueArchive:
			r.SetIssueArchive(req)
		case protocol.TaskControlKind_IssueUnarchive:
			r.SetIssueUnarchive(req)
		case protocol.TaskControlKind_IssueShow:
			r.SetIssueShow(req)
		}
	}, nil)
}

func (e *issueEnv) list(t *testing.T, conn *fakeConn) []protocol.IssueRow {
	t.Helper()
	resp := e.send(t, conn, protocol.TaskControlKind_IssueList, func(r *protocol.TaskControlRequest) {
		r.SetIssueList(protocol.IssueListRequest{})
	}, nil)
	r := issueResp(t, resp)
	if r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("list: %v", r.Status)
	}
	var body protocol.IssueListBody
	conn.streamBody(t, r.StreamId, &body)
	return body.Rows
}

func (e *issueEnv) decide(t *testing.T, conn *fakeConn, id string, proposal int, text string) protocol.TaskControlResponse {
	t.Helper()
	req := protocol.IssueDecideRequest{Id: issueIDOf(t, id)}
	if proposal >= 0 {
		req.SetProposalPresent(true)
		req.SetProposal(uint8(proposal))
	}
	req.BodyStreamId = 0
	var body *protocol.IssueBody
	if text != "" {
		req.BodyStreamId = issueBodyID
		body = issueBody("", "", "", text)
	}
	return e.send(t, conn, protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) { r.SetIssueDecide(req) }, body)
}

func (e *issueEnv) stored(t *testing.T, id string) Issue {
	t.Helper()
	i, ok := e.store.Get(id)
	if !ok {
		t.Fatalf("issue %s missing", id)
	}
	return i
}

// seedIssue stores an open issue filed by filer ("" = the operator).
func (e *issueEnv) seedIssue(t *testing.T, title, filer string) string {
	t.Helper()
	added, err := e.store.Add(Issue{Title: title, Body: "body", Repo: "/r", Agent: "claude", Filer: filer, CreatedAt: issueNow})
	if err != nil {
		t.Fatal(err)
	}
	return added.ID
}

func TestIssueNewFilesAndDedupes(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	r := e.newIssue(t, op, "flaky test", "TestX fails", "https://example.invalid/1", "retry", "pin the seed")
	if r.Status != protocol.IssueStatus_Ok || r.IssueState != protocol.IssueState_Open {
		t.Fatalf("new: %v %q", r.Status, r.Message)
	}
	id := issueHex(r.Id)
	i := e.stored(t, id)
	if i.Title != "flaky test" || i.Body != "TestX fails" || i.Key != "https://example.invalid/1" || i.Repo != "/r" || i.Filer != "" ||
		len(i.Proposals) != 2 || i.Proposals[1].Text != "pin the seed" || i.State != protocol.IssueState_Open {
		t.Errorf("stored = %+v", i)
	}
	wantKinds(t, i, protocol.IssueHistoryKind_Filed)

	again := e.newIssue(t, op, "same thing", "again", "https://example.invalid/1")
	if again.Status != protocol.IssueStatus_Exists || issueHex(again.Id) != id {
		t.Errorf("second new with the key: %v id %s, want exists with %s", again.Status, issueHex(again.Id), id)
	}
	if n := len(e.store.List()); n != 1 {
		t.Errorf("%d issues stored, want 1", n)
	}
	if e.mu.Lock(); len(e.changed) != 1 {
		t.Errorf("OnChanged called %d times, want once (the filing)", len(e.changed))
	}
	e.mu.Unlock()

	// A title is required; limits refuse and never cut.
	if r := e.newIssue(t, op, "", "no title", ""); r.Status != protocol.IssueStatus_BadBody {
		t.Errorf("no title: %v, want bad_body", r.Status)
	}
	if r := e.newIssue(t, op, strings.Repeat("x", 257), "b", ""); r.Status != protocol.IssueStatus_TooLong {
		t.Errorf("long title: %v, want too_long", r.Status)
	}
}

// A key the caller cannot read answers exists with NO id: the answer must not
// reveal an issue outside the caller's reach (D21).
func TestIssueNewInvisibleKeyNoID(t *testing.T) {
	e := newIssueEnv(t)
	if r := e.newIssue(t, e.operator(), "operator's", "b", "K"); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("operator new: %v", r.Status)
	}
	agent, _ := e.agent(t, issueEditBit, "")
	r := e.newIssue(t, agent, "mine", "b", "K")
	if r.Status != protocol.IssueStatus_Exists {
		t.Fatalf("status %v, want exists", r.Status)
	}
	if r.Id != (protocol.IssueID{}) {
		t.Errorf("exists leaked the id of an issue the caller cannot read: %s", issueHex(r.Id))
	}
	if n := len(e.store.List()); n != 1 {
		t.Errorf("%d issues stored, want 1", n)
	}
}

// issue_edit files, edits, proposes, closes, reopens and removes, but never starts a task.
func TestIssueEditOnlyCallerCannotDecide(t *testing.T) {
	e := newIssueEnv(t)
	agent, self := e.agent(t, issueEditBit|protocol.Capability_Spawn, "")
	id := issueHex(e.newIssue(t, agent, "t", "b", "").Id)
	resp := e.decide(t, agent, id, -1, "go")
	pd := resp.PermissionDenied()
	if resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil ||
		pd.RequestedKind != protocol.TaskControlKind_IssueDecide || pd.RequiredCap != protocol.Capability_IssueDecide {
		t.Fatalf("decide without issue_decide: %+v", resp)
	}
	if e.mu.Lock(); len(e.decided) != 0 {
		t.Error("a decide reached the server without the bit")
	}
	e.mu.Unlock()
	if i := e.stored(t, id); i.Filer != self || i.State != protocol.IssueState_Open {
		t.Errorf("issue = %+v", i)
	}
}

func TestIssueDecideNeedsSpawn(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := e.seedIssue(t, "t", "")
	agent, _ := e.agent(t, protocol.Capability_IssueDecide|protocol.Capability_IssueEdit, "")
	resp := e.decide(t, agent, id, -1, "go")
	pd := resp.PermissionDenied()
	if resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil || pd.RequiredCap != protocol.Capability_Spawn {
		t.Fatalf("decide without spawn: %+v", resp)
	}
	if e.mu.Lock(); len(e.decided) != 0 {
		t.Error("a decide reached the server without spawn")
	}
	e.mu.Unlock()

	// The operator holds spawn: the decide reaches the server with a minted
	// permit carrying a grant bounded by the decider, and the response names the task.
	if r := issueResp(t, e.decide(t, op, id, -1, "go")); r.Status != protocol.IssueStatus_Ok || r.TaskId == (protocol.TaskID{}) {
		t.Fatalf("operator decide: %v %q task %v", r.Status, r.Message, r.TaskId)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 1 || !e.decided[0].Permit.Valid() || e.decided[0].Text != "go" || e.decided[0].Proposal != -1 ||
		e.decided[0].Decider != (protocol.TaskID{}) {
		t.Fatalf("decide input = %+v", e.decided)
	}
	if e.decided[0].Permit.Grant().Caps != protocol.Capability_None {
		t.Errorf("a decide that asked for no caps granted %v: absent authority is the least", e.decided[0].Permit.Grant().Caps)
	}
	if e.decided[0].Deadline != 0 {
		t.Errorf("deadline = %v, want 0 (the server's default applies)", e.decided[0].Deadline)
	}
}

// The authority a decide asks for is bounded by what the decider holds: a task
// cannot hand out a capability it lacks.
func TestIssueDecideGrantBoundedByDecider(t *testing.T) {
	e := newIssueEnv(t)
	parentConn, parent := e.agent(t, protocol.Capability_IssueDecide|protocol.Capability_Spawn|protocol.Capability_FileRead, "")
	_, filer := e.agent(t, protocol.Capability_IssueEdit, parent) // a child of the decider files the issue
	id := e.seedIssue(t, "child's", filer)

	decide := func(caps protocol.Capability) protocol.IssueResponse {
		req := protocol.IssueDecideRequest{Id: issueIDOf(t, id)}
		req.SetRequestedCapsPresent(true)
		req.SetRequestedCaps(caps)
		req.SetProposalPresent(false)
		req.BodyStreamId = issueBodyID
		resp := e.send(t, parentConn, protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) { r.SetIssueDecide(req) }, issueBody("", "", "", "go"))
		return issueResp(t, resp)
	}
	// cancel is not the decider's: the decide is refused and nothing reaches
	// the server.
	if r := decide(protocol.Capability_FileRead | protocol.Capability_Cancel); r.Status != protocol.IssueStatus_ScopeNotPermitted ||
		!strings.Contains(string(r.Message), "cancel not held by you") {
		t.Fatalf("decide beyond the decider: %v %q, want ScopeNotPermitted naming cancel", r.Status, r.Message)
	}
	e.mu.Lock()
	n := len(e.decided)
	e.mu.Unlock()
	if n != 0 {
		t.Fatalf("a refused decide reached the server (%d)", n)
	}
	// Exactly what the decider holds goes through as asked.
	if r := decide(protocol.Capability_FileRead); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("decide: %v %q", r.Status, r.Message)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 1 {
		t.Fatalf("%d decides reached the server", len(e.decided))
	}
	in := e.decided[0]
	if got := in.Permit.Grant().Caps; got != protocol.Capability_FileRead {
		t.Errorf("the started task's caps = %v, want file_read as asked", got)
	}
	if hex.EncodeToString(in.Decider.Id[:]) != parent || in.DeciderKind != protocol.ClientKind_Agent {
		t.Errorf("decider = %x kind %v, want the parent task and agent", in.Decider.Id, in.DeciderKind)
	}
}

// The task that filed an issue, and its descendants, may decide it: the
// started task's authority is bounded by the decider's (D15), so the filer
// gains nothing it could not get from session new. What pins who answered is
// the record: the decide input carries the deciding task and its client kind.
func TestIssueDecideByFilerAndDescendantRecordsTheDecider(t *testing.T) {
	e := newIssueEnv(t)
	filerConn, filer := e.agent(t, issueAgentCaps, "")
	own := issueHex(e.newIssue(t, filerConn, "t", "b", "").Id)
	forChild := issueHex(e.newIssue(t, filerConn, "for the child", "b", "").Id)

	if r := issueResp(t, e.decide(t, filerConn, own, -1, "go")); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("filer deciding its own issue: %v %q", r.Status, r.Message)
	}
	// A child reaches its parent's issue only through a scope that covers the
	// parent; the default subtree scope does not.
	scope := authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: authority.IssueDecideCap, Base: protocol.ScopeBase_Global},
	}}
	childConn, child := e.agentScoped(t, issueAgentCaps, scope, filer)
	if r := issueResp(t, e.decide(t, childConn, forChild, -1, "go")); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("a descendant of the filer deciding: %v %q", r.Status, r.Message)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 2 {
		t.Fatalf("%d decides reached the server, want 2", len(e.decided))
	}
	for n, want := range []string{filer, child} {
		in := e.decided[n]
		if hex.EncodeToString(in.Decider.Id[:]) != want || in.DeciderKind != protocol.ClientKind_Agent {
			t.Errorf("decide %d: decider = %x kind %v, want %s and agent", n, in.Decider.Id, in.DeciderKind, want)
		}
	}
}

func TestIssueAgentSeesOnlyOwnSubtree(t *testing.T) {
	e := newIssueEnv(t)
	aConn, a := e.agent(t, issueEditBit, "")
	bConn, _ := e.agent(t, issueEditBit, "")
	cConn, _ := e.agent(t, issueEditBit, a) // a's child
	idA := issueHex(e.newIssue(t, aConn, "a's", "b", "").Id)
	idC := issueHex(e.newIssue(t, cConn, "c's", "b", "").Id)

	titles := func(conn *fakeConn) string {
		var out []string
		for _, r := range e.list(t, conn) {
			out = append(out, string(r.Title))
		}
		sort.Strings(out) // the list's order is not the subject here
		return strings.Join(out, ",")
	}
	if got := titles(aConn); got != "a's,c's" {
		t.Errorf("a sees %q, want its own and its child's", got)
	}
	if got := titles(cConn); got != "c's" {
		t.Errorf("c sees %q, want only its own", got)
	}
	if got := titles(bConn); got != "" {
		t.Errorf("an unrelated agent sees %q", got)
	}
	for name, c := range map[string]*fakeConn{"b": bConn, "c on a's": cConn} {
		id := idA
		if name == "b" {
			id = idC
		}
		for _, k := range []protocol.TaskControlKind{protocol.TaskControlKind_IssueShow, protocol.TaskControlKind_IssueClose, protocol.TaskControlKind_IssueRm} {
			if r := issueResp(t, e.byID(t, c, k, id)); r.Status != protocol.IssueStatus_NoSuchIssue {
				t.Errorf("%s %v on an issue out of reach: %v, want no_such_issue (never permission_denied)", name, k, r.Status)
			}
		}
	}
}

func TestIssueAgentCannotSeeOperatorIssue(t *testing.T) {
	e := newIssueEnv(t)
	id := e.seedIssue(t, "operator's", "")
	agent, _ := e.agent(t, issueAgentCaps, "")
	if rows := e.list(t, agent); len(rows) != 0 {
		t.Errorf("an agent listed %d operator-filed issues", len(rows))
	}
	if r := issueResp(t, e.byID(t, agent, protocol.TaskControlKind_IssueShow, id)); r.Status != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("show: %v", r.Status)
	}
	if r := issueResp(t, e.decide(t, agent, id, -1, "go")); r.Status != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("decide: %v", r.Status)
	}
	// The operator sees it.
	if rows := e.list(t, e.operator()); len(rows) != 1 {
		t.Errorf("the operator lists %d issues, want 1", len(rows))
	}
}

// issueMax issues of the largest size: the response is a small fixed frame (one
// datagram) and the rows arrive on the stream.
func TestIssueListStreamsAtCap(t *testing.T) {
	e := newIssueEnv(t)
	long := strings.Repeat("あ", protocol.IssueTitleMax)
	for n := 0; n < issueMax; n++ {
		if _, err := e.store.Add(Issue{Title: long, Body: strings.Repeat("b", 100), Key: strings.Repeat("k", protocol.IssueKeyMax-3) + strconv.Itoa(100+n),
			Repo: "/" + strings.Repeat("r", 200), Agent: "claude", CreatedAt: issueNow.Add(time.Duration(n) * time.Second)}); err != nil {
			t.Fatalf("issue %d: %v", n, err)
		}
	}
	op := e.operator()
	resp := e.send(t, op, protocol.TaskControlKind_IssueList, func(r *protocol.TaskControlRequest) { r.SetIssueList(protocol.IssueListRequest{}) }, nil)
	if frame := resp.MustAppend(nil); len(frame) > 1100 {
		t.Errorf("the list response frame is %d bytes; it must stay a single small datagram", len(frame))
	}
	r := issueResp(t, resp)
	if r.StreamId == 0 {
		t.Fatal("the list names no stream")
	}
	var body protocol.IssueListBody
	op.streamBody(t, r.StreamId, &body)
	if len(body.Rows) != issueMax {
		t.Fatalf("%d rows on the stream, want %d", len(body.Rows), issueMax)
	}
	if string(body.Rows[0].Title) != long {
		t.Error("the title was cut")
	}
	// show on the same: a body at the limit travels on its stream too.
	id := issueHex(body.Rows[0].Id)
	shown := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueShow, id))
	var d protocol.IssueDetail
	op.streamBody(t, shown.StreamId, &d)
	if issueHex(d.Row.Id) != id || len(d.Body) != 100 || string(d.Agent) != "claude" {
		t.Errorf("detail = %+v", d.Row)
	}
}

func TestIssueClientHelloClaimingIssueRefused(t *testing.T) {
	h := &TaskHandler{}
	recordOperator(h, objproto.ConnectionID{})
	cid := objproto.MustParseConnectionID("ws:127.0.0.1:8539-92")
	fc := &fakeConn{id: cid}
	if st := h.RecordClientIdentity(cid, fc, &protocol.ClientHello{Kind: protocol.ClientKind_Issue}); st != protocol.ClientHelloStatus_NotPermitted {
		t.Fatalf("status = %v, want not_permitted", st)
	}
	if k := h.lookupClientKind(cid); k != protocol.ClientKind_Unspecified {
		t.Fatalf("a refused hello was recorded as kind %v", k)
	}
}

func TestIssueCentralCapDenials(t *testing.T) {
	e := newIssueEnv(t)
	agent, _ := e.agent(t, protocol.Capability_FileRead, "")
	id := issueIDOf(t, strings.Repeat("ab", 16))
	for kind, want := range map[protocol.TaskControlKind]protocol.Capability{
		protocol.TaskControlKind_IssueNew:     protocol.Capability_IssueEdit,
		protocol.TaskControlKind_IssueEdit:    protocol.Capability_IssueEdit,
		protocol.TaskControlKind_IssuePropose: protocol.Capability_IssueEdit,
		protocol.TaskControlKind_IssueDecide:  protocol.Capability_IssueDecide,
		protocol.TaskControlKind_IssueClose:   protocol.Capability_IssueEdit,
		protocol.TaskControlKind_IssueReopen:  protocol.Capability_IssueEdit,
		protocol.TaskControlKind_IssueRm:      protocol.Capability_IssueEdit,
		protocol.TaskControlKind_IssueList:    protocol.Capability_IssueView,
		protocol.TaskControlKind_IssueShow:    protocol.Capability_IssueView,
		protocol.TaskControlKind_IssueStats:   protocol.Capability_IssueView,
	} {
		resp := e.send(t, agent, kind, func(r *protocol.TaskControlRequest) {
			switch kind {
			case protocol.TaskControlKind_IssueNew:
				r.SetIssueNew(protocol.IssueNewRequest{})
			case protocol.TaskControlKind_IssueEdit:
				r.SetIssueEdit(protocol.IssueEditRequest{Id: id})
			case protocol.TaskControlKind_IssuePropose:
				r.SetIssuePropose(protocol.IssueProposeRequest{Id: id})
			case protocol.TaskControlKind_IssueDecide:
				r.SetIssueDecide(protocol.IssueDecideRequest{Id: id})
			case protocol.TaskControlKind_IssueClose:
				r.SetIssueClose(protocol.IssueIDRequest{Id: id})
			case protocol.TaskControlKind_IssueReopen:
				r.SetIssueReopen(protocol.IssueIDRequest{Id: id})
			case protocol.TaskControlKind_IssueRm:
				r.SetIssueRm(protocol.IssueIDRequest{Id: id})
			case protocol.TaskControlKind_IssueList:
				r.SetIssueList(protocol.IssueListRequest{})
			case protocol.TaskControlKind_IssueShow:
				r.SetIssueShow(protocol.IssueIDRequest{Id: id})
			case protocol.TaskControlKind_IssueStats:
				r.SetIssueStats(protocol.IssueStatsRequest{})
			}
		}, nil)
		pd := resp.PermissionDenied()
		if resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil || pd.RequestedKind != kind || pd.RequiredCap != want {
			t.Errorf("%v without its bit: %+v", kind, resp)
		}
	}
	// Either bit opens ls and show; issue_decide alone is enough.
	dec, _ := e.agent(t, protocol.Capability_IssueDecide, "")
	if rows := e.list(t, dec); len(rows) != 0 {
		t.Errorf("rows = %d", len(rows))
	}
}

func TestIssueRmOnlyClosed(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := e.seedIssue(t, "t", "")
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueRm, id)); r.Status != protocol.IssueStatus_NotClosed {
		t.Errorf("rm of an open issue: %v, want not_closed", r.Status)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueClose, id)); r.Status != protocol.IssueStatus_Ok || r.IssueState != protocol.IssueState_Closed {
		t.Fatalf("close: %v", r.Status)
	}
	if i := e.stored(t, id); i.CloseReason != protocol.IssueCloseReason_Dropped {
		t.Errorf("close reason = %v, want dropped", i.CloseReason)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueClose, id)); r.Status != protocol.IssueStatus_NotOpen {
		t.Errorf("close of a closed issue: %v, want not_open", r.Status)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueReopen, id)); r.Status != protocol.IssueStatus_Ok || r.IssueState != protocol.IssueState_Open {
		t.Fatalf("reopen: %v", r.Status)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueReopen, id)); r.Status != protocol.IssueStatus_NotClosed {
		t.Errorf("reopen of an open issue: %v, want not_closed", r.Status)
	}
	e.byID(t, op, protocol.TaskControlKind_IssueClose, id)
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueRm, id)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("rm of a closed issue: %v", r.Status)
	}
	if _, ok := e.store.Get(id); ok {
		t.Error("the issue is still stored")
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueRm, id)); r.Status != protocol.IssueStatus_NoSuchIssue {
		t.Errorf("rm twice: %v, want no_such_issue", r.Status)
	}
}

// edit and propose act only while the issue is open, keep the key, and cap the
// proposals at eight.
func TestIssueEditAndProposeRules(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := issueHex(e.newIssue(t, op, "t", "b", "K").Id)

	edit := func(body *protocol.IssueBody, repo string) protocol.IssueResponse {
		req := protocol.IssueEditRequest{Id: issueIDOf(t, id), BodyStreamId: issueBodyID}
		if repo != "" {
			req.SetRepoPresent(true)
			req.SetRepoPath([]byte(repo))
		}
		return issueResp(t, e.send(t, op, protocol.TaskControlKind_IssueEdit, func(r *protocol.TaskControlRequest) { r.SetIssueEdit(req) }, body))
	}
	if r := edit(issueBody("new title", "", "", ""), "/other"); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("edit: %v %q", r.Status, r.Message)
	}
	if i := e.stored(t, id); i.Title != "new title" || i.Body != "b" || i.Repo != "/other" || i.Key != "K" {
		t.Errorf("after edit: %+v", i)
	}
	if r := edit(issueBody("", "", "other-key", ""), ""); r.Status != protocol.IssueStatus_BadBody {
		t.Errorf("a key change: %v, want bad_body", r.Status)
	}
	propose := func(text string) protocol.IssueResponse {
		req := protocol.IssueProposeRequest{Id: issueIDOf(t, id), BodyStreamId: issueBodyID}
		return issueResp(t, e.send(t, op, protocol.TaskControlKind_IssuePropose, func(r *protocol.TaskControlRequest) { r.SetIssuePropose(req) }, issueBody("", "", "", text)))
	}
	for n := 0; n < protocol.IssueProposalsMax; n++ {
		if r := propose("p" + strconv.Itoa(n)); r.Status != protocol.IssueStatus_Ok {
			t.Fatalf("proposal %d: %v", n, r.Status)
		}
	}
	if r := propose("one too many"); r.Status != protocol.IssueStatus_TooLong {
		t.Errorf("the ninth proposal: %v, want too_long", r.Status)
	}
	if r := propose(""); r.Status != protocol.IssueStatus_BadBody {
		t.Errorf("an empty proposal: %v, want bad_body", r.Status)
	}
	// A closed issue takes neither.
	e.byID(t, op, protocol.TaskControlKind_IssueClose, id)
	if r := edit(issueBody("x", "", "", ""), ""); r.Status != protocol.IssueStatus_NotOpen {
		t.Errorf("edit of a closed issue: %v, want not_open", r.Status)
	}
	if r := propose("late"); r.Status != protocol.IssueStatus_NotOpen {
		t.Errorf("propose on a closed issue: %v, want not_open", r.Status)
	}
	i := e.stored(t, id)
	wantKinds(t, i, append(append([]protocol.IssueHistoryKind{protocol.IssueHistoryKind_Filed, protocol.IssueHistoryKind_Edited},
		repeatKind(protocol.IssueHistoryKind_Proposed, protocol.IssueProposalsMax)...), protocol.IssueHistoryKind_Closed)...)
}

func repeatKind(k protocol.IssueHistoryKind, n int) []protocol.IssueHistoryKind {
	out := make([]protocol.IssueHistoryKind, n)
	for i := range out {
		out[i] = k
	}
	return out
}

// A task row names the issue that started it (D16).
func TestIssueTaskRowCarriesIssueID(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := e.seedIssue(t, "t", "")
	task := e.h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.ClientKind_Issue, protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_FileRead, Scope: authority.DefaultScope()}, "claude")
	if err := e.store.Update(id, func(i *Issue) error {
		i.State, i.TaskIDs = protocol.IssueState_Running, []string{task}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.send(t, op, protocol.TaskControlKind_List, func(r *protocol.TaskControlRequest) { r.SetList(defaultListQuery()) }, nil)
	resp := lastTaskControlResponse(t, op)
	lr := resp.List()
	if lr == nil {
		t.Fatalf("no list response: %+v", resp)
	}
	var body protocol.ListResultBody
	op.streamBody(t, lr.StreamId, &body)
	var found bool
	for _, row := range body.Tasks {
		if hex.EncodeToString(row.Id.Id[:]) != task {
			continue
		}
		found = true
		if !row.IssuePresent() || row.IssueId() == nil || issueHex(*row.IssueId()) != id || row.OriginKind != protocol.ClientKind_Issue {
			t.Errorf("row = %+v, want issue %s", row, id)
		}
	}
	if !found {
		t.Fatal("the task is not listed")
	}
}

// The issues.status stream tells a subscriber of exactly the issues its own
// `issue ls` shows; a removed issue only the operator.
func TestIssueStatusEventVisibleOnlyWhereLsShows(t *testing.T) {
	e := newIssueEnv(t)
	aConn, a := e.agent(t, issueEditBit, "")
	bConn, _ := e.agent(t, issueEditBit, "")
	noBit, _ := e.agent(t, protocol.Capability_FileRead, "")
	op := e.operator()
	own := Issue{ID: "x", Filer: a}
	if !e.h.issueEventVisibleTo(aConn.ConnectionID(), own, true) || !e.h.issueEventVisibleTo(op.ConnectionID(), own, true) {
		t.Error("the filer and the operator must be told")
	}
	if e.h.issueEventVisibleTo(bConn.ConnectionID(), own, true) {
		t.Error("an unrelated agent was told of another subtree's issue")
	}
	if e.h.issueEventVisibleTo(noBit.ConnectionID(), Issue{ID: "y", Filer: ""}, true) {
		t.Error("a holder of no issue bit was told")
	}
	if e.h.issueEventVisibleTo(aConn.ConnectionID(), own, false) || !e.h.issueEventVisibleTo(op.ConnectionID(), own, false) {
		t.Error("a removed issue is told to the operator only")
	}
}

// Every issue body a request names is cancelled when the request is refused.
func TestIssuePayloadStreamsAreNamed(t *testing.T) {
	var n protocol.IssueNewRequest
	n.BodyStreamId = 7
	var d protocol.IssueDecideRequest
	d.BodyStreamId, d.GrantConditionsStreamId = 8, 9
	for _, c := range []struct {
		kind protocol.TaskControlKind
		set  func(*protocol.TaskControlRequest)
		want []uint64
	}{
		{protocol.TaskControlKind_IssueNew, func(r *protocol.TaskControlRequest) { r.SetIssueNew(n) }, []uint64{7}},
		{protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) { r.SetIssueDecide(d) }, []uint64{8, 9}},
	} {
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: c.kind}}
		c.set(req)
		got := payloadStreamsOf(req)
		if len(got) != len(c.want) || (len(got) > 0 && got[0] != c.want[0]) || (len(got) > 1 && got[1] != c.want[1]) {
			t.Errorf("%v: streams %v, want %v", c.kind, got, c.want)
		}
	}
}

// A reopened issue is open again with no decision: the old one belonged to the
// run that ended.
func TestIssueReopenClearsTheDecision(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := e.seedIssue(t, "t", "")
	if err := e.store.Update(id, func(i *Issue) error {
		i.State, i.CloseReason = protocol.IssueState_Closed, protocol.IssueCloseReason_TaskFailed
		i.Decision = &IssueDecision{Proposal: 0, Text: "old", At: issueNow}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := issueResp(t, e.byID(t, op, protocol.TaskControlKind_IssueReopen, id)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("reopen: %v", r.Status)
	}
	if i := e.stored(t, id); i.Decision != nil {
		t.Errorf("a reopened issue kept its decision: %+v", i.Decision)
	}
}

// The deadline of a decision is bounded: a runaway number is refused, not run.
func TestIssueDecideRefusesAnAbsurdDeadline(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := e.seedIssue(t, "t", "")
	req := protocol.IssueDecideRequest{Id: issueIDOf(t, id)}
	req.SetProposalPresent(true)
	req.SetProposal(0)
	req.SetDeadlinePresent(true)
	req.SetDeadlineMs(uint64(366 * 24 * time.Hour / time.Millisecond))
	r := issueResp(t, e.send(t, op, protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) { r.SetIssueDecide(req) }, nil))
	if r.Status != protocol.IssueStatus_BadBody {
		t.Errorf("a one-year deadline: %v, want bad_body", r.Status)
	}
}

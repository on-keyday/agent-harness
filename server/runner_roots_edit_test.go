package server

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Editing a runner's roots file from a client
// (docs/superpowers/specs/2026-12-24-runner-roots-remote-edit-design.md §5, §6):
// the bit, its scope, which runner a name is, and the one answer.

type rootsFixture struct {
	*updateFixture
	rh *RunnerHandler
}

func newRootsFixture(t *testing.T) *rootsFixture {
	f := &rootsFixture{updateFixture: newUpdateFixture(t)}
	f.h.RootsEditWait = 5 * time.Second
	f.h.AwaitsAnswer = (&Server{taskHandler: f.h}).awaitsAnswer
	f.rh = &RunnerHandler{Registry: f.h.Registry, Tasks: f.h.Tasks, Now: time.Now, Facts: gateFacts{f.h}, OnRootsEdited: f.h.rootsEdited}
	return f
}

// addEditable registers a runner that answers edit_roots.
func (f *rootsFixture) addEditable(t *testing.T, cid, identity string, key ed25519.PublicKey, tasks ...string) RunnerEntry {
	t.Helper()
	e := f.add(t, cid, identity, key, nil, tasks...)
	f.n.reg.mu.Lock()
	live := f.n.reg.runners[e.ID]
	live.EditRoots, live.RemoteEdit = true, true
	live.AllowedRoots, live.RootModes = []string{"/srv/repo"}, []protocol.TaskWorkMode{workMode(false, true)}
	f.n.reg.mu.Unlock()
	got, _ := f.n.reg.Get(e.ID)
	return got
}

// ask sends one edit and does not wait.
func (f *rootsFixture) ask(t *testing.T, conn *fakeConn, target string, e protocol.RootsEdit) {
	t.Helper()
	r := protocol.RunnerRootsEditRequest{Edit: e}
	r.SetTarget([]byte(target))
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerRootsEdit, RequestId: 9}}
	req.SetRunnerRootsEdit(r)
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
}

func (f *rootsFixture) answerOn(t *testing.T, conn *fakeConn) (protocol.RootsEditStatus, *protocol.RunnerRootsEditBody) {
	t.Helper()
	var resp protocol.TaskControlResponse
	eventually(t, "a runner_roots_edit answer", func() bool {
		conn.sentMu.Lock()
		n := len(conn.sent)
		conn.sentMu.Unlock()
		if n == 0 {
			return false
		}
		resp = lastTaskControlResponse(t, conn)
		return resp.RunnerRootsEdit() != nil
	})
	m := resp.RunnerRootsEdit()
	if m.StreamId == 0 {
		return m.Status, nil
	}
	var body protocol.RunnerRootsEditBody
	if err := body.DecodeExact(conn.sendStreamBytes(t, m.StreamId)); err != nil {
		t.Fatal(err)
	}
	return m.Status, &body
}

// editsSentTo is the edit_roots requests sent on c.
func editsSentTo(c ConnHandle) []protocol.EditRootsRequest {
	fc := c.(*fakeConn)
	fc.sentMu.Lock()
	defer fc.sentMu.Unlock()
	var out []protocol.EditRootsRequest
	for _, b := range fc.sent {
		if len(b) == 0 || appwire.AppKind(b[0]) != appwire.AppKind_RunnerControl {
			continue
		}
		var req protocol.RunnerRequest
		if _, err := req.Decode(b[1:]); err == nil && req.Kind == protocol.RunnerRequestType_EditRoots {
			out = append(out, *req.EditRoots())
		}
	}
	return out
}

// answer is the runner on conn answering request id, through the real route.
func (f *rootsFixture) answer(t *testing.T, conn ConnHandle, id uint32, res protocol.RootsEditResult) {
	t.Helper()
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_RootsEdited}
	m.SetRootsEdited(protocol.RootsEdited{RequestId: id, Result: res})
	f.rh.Handle(conn, encodeRunnerMessage(t, m))
}

func rmRoot(path string) protocol.RootsEdit {
	e := protocol.RootsEdit{Op: protocol.RootsEditOp_RemoveRoot}
	e.SetPath([]byte(path))
	return e
}

func doneResult(path string) protocol.RootsEditResult {
	r := protocol.RootsEditResult{Status: protocol.RootsEditStatus_Done, Mode: workMode(false, true), MaxTasks: 4}
	r.SetPath([]byte(path))
	return r
}

// The runner is asked with who asked, its answer comes back whole, and a
// removal says how many live tasks go on in that root.
func TestRootsEditRoundTrip(t *testing.T) {
	f := newRootsFixture(t)
	in := f.h.Tasks.Create("/srv/repo", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{}, "")
	out := f.h.Tasks.Create("/srv/other", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{}, "")
	e := f.addEditable(t, "ws:10.0.0.1:7001-1", "0a", f.newKey(t, "gate-1"), in, out)

	conn := keyVerbConn(f.h)
	f.ask(t, conn, "gate-1", rmRoot("/srv/repo"))
	sent := editsSentTo(e.Conn)
	if len(sent) != 1 || string(sent[0].By) != "operator" || string(sent[0].Edit.Path) != "/srv/repo" || sent[0].Edit.Op != protocol.RootsEditOp_RemoveRoot {
		t.Fatalf("sent %+v", sent)
	}
	f.answer(t, e.Conn, sent[0].RequestId, doneResult("/srv/repo"))
	st, body := f.answerOn(t, conn)
	if st != protocol.RootsEditStatus_Done || body.Runner.Id != e.Identity || string(body.Label) != "gate-1" ||
		string(body.Result.Path) != "/srv/repo" || body.LiveTasks != 1 {
		t.Fatalf("%v %+v", st, body)
	}
	// The runner's refusal is passed on in its words.
	conn = keyVerbConn(f.h)
	f.ask(t, conn, e.Identity.Hex()[:8], rmRoot("/srv/repo"))
	sent = editsSentTo(e.Conn)
	no := protocol.RootsEditResult{Status: protocol.RootsEditStatus_Refused}
	no.SetMessage([]byte("/srv/repo is the only root"))
	f.answer(t, e.Conn, sent[1].RequestId, no)
	if st, body = f.answerOn(t, conn); st != protocol.RootsEditStatus_Refused || string(body.Result.Message) != "/srv/repo is the only root" || body.LiveTasks != 0 {
		t.Fatalf("%v %+v", st, body)
	}
}

// An answer is taken from the runner that was asked only.
func TestRootsEditAnswerFromAnotherRunnerIsDropped(t *testing.T) {
	f := newRootsFixture(t)
	e := f.addEditable(t, "ws:10.0.0.1:7001-1", "0a", f.newKey(t, "gate-1"))
	other := f.addEditable(t, "ws:10.0.0.2:7001-1", "0b", f.newKey(t, "gate-2"))
	conn := keyVerbConn(f.h)
	f.ask(t, conn, "gate-1", rmRoot("/srv/repo"))
	id := editsSentTo(e.Conn)[0].RequestId
	f.answer(t, other.Conn, id, doneResult("/forged"))
	f.answer(t, e.Conn, id+1, doneResult("/wrong-id"))
	f.answer(t, e.Conn, id, doneResult("/srv/repo"))
	if st, body := f.answerOn(t, conn); st != protocol.RootsEditStatus_Done || string(body.Result.Path) != "/srv/repo" {
		t.Fatalf("%v %+v", st, body)
	}
}

func TestRootsEditNoAnswer(t *testing.T) {
	f := newRootsFixture(t)
	f.h.RootsEditWait = 30 * time.Millisecond
	e := f.addEditable(t, "ws:10.0.0.1:7001-1", "0a", f.newKey(t, "gate-1"))
	conn := keyVerbConn(f.h)
	f.ask(t, conn, "gate-1", rmRoot("/srv/repo"))
	if st, body := f.answerOn(t, conn); st != protocol.RootsEditStatus_NoAnswer || body.Runner.Id != e.Identity {
		t.Fatalf("%v %+v", st, body)
	}
	// One that comes later is dropped, not kept.
	f.answer(t, e.Conn, editsSentTo(e.Conn)[0].RequestId, doneResult("/srv/repo"))
	f.h.rootsEdits.mu.Lock()
	defer f.h.rootsEdits.mu.Unlock()
	if len(f.h.rootsEdits.sent) != 0 {
		t.Fatalf("%d requests still waited for", len(f.h.rootsEdits.sent))
	}
}

// A runner from before edit_roots drops its connection on it, so it is sent
// nothing; one that does not agree to edits is asked, and refuses in words
// that name its file.
func TestRootsEditOldRunnerIsSentNothing(t *testing.T) {
	f := newRootsFixture(t)
	old := f.add(t, "ws:10.0.0.1:7001-1", "0a", f.newKey(t, "old"), nil)
	conn := keyVerbConn(f.h)
	f.ask(t, conn, "old", rmRoot("/srv/repo"))
	if st, _ := f.answerOn(t, conn); st != protocol.RootsEditStatus_Unsupported {
		t.Fatalf("%v", st)
	}
	if fc := old.Conn.(*fakeConn); len(fc.sent) != 0 {
		t.Fatalf("an old runner was sent %d messages", len(fc.sent))
	}
	long := keyVerbConn(f.h)
	e := f.addEditable(t, "ws:10.0.0.2:7001-1", "0b", f.newKey(t, "new"))
	f.ask(t, long, "new", rmRoot("/"+strings.Repeat("a", protocol.MaxRootsEditPathLen)))
	if st, _ := f.answerOn(t, long); st != protocol.RootsEditStatus_NotSent || len(editsSentTo(e.Conn)) != 0 {
		t.Fatalf("a path over the bound: %v, %d sent", st, len(editsSentTo(e.Conn)))
	}
}

func TestRootsEditRunnerNames(t *testing.T) {
	f := newRootsFixture(t)
	a := f.addEditable(t, "ws:10.0.0.1:7001-1", "0a", f.newKey(t, "gate-1"))
	b := f.addEditable(t, "ws:10.0.0.2:7001-1", "0b", f.newKey(t, "twin"))
	f.newKey(t, "twin") // a second key with that label, connected or not
	shared := f.newKey(t, "pair")
	f.addEditable(t, "ws:10.0.0.3:7001-1", "0c", shared)
	f.addEditable(t, "ws:10.0.0.3:7001-2", "0d", shared)
	f.newKey(t, "away")
	f.addEditable(t, "ws:10.0.0.4:7001-1", "0e", f.newKey(t, a.Identity.Hex()[:8])) // a label spelled as a's id
	f.h.RootsEditWait = time.Millisecond
	const reached = protocol.RootsEditStatus_NoAnswer // sent, and nobody answers here
	for name, want := range map[string]protocol.RootsEditStatus{
		"gate-1":                reached,
		b.Identity.Hex()[:8]:    reached,
		"twin":                  protocol.RootsEditStatus_Ambiguous,
		"pair":                  protocol.RootsEditStatus_Ambiguous,
		a.Identity.Hex()[:8]:    protocol.RootsEditStatus_Ambiguous,
		"away":                  protocol.RootsEditStatus_NotFound,
		"h-0a":                  protocol.RootsEditStatus_NotFound, // a hostname is no name
		a.Identity.Hex()[:7]:    protocol.RootsEditStatus_NotFound,
		"":                      protocol.RootsEditStatus_NotFound,
		"00000000000000000bad1": protocol.RootsEditStatus_NotFound,
	} {
		conn := keyVerbConn(f.h)
		f.ask(t, conn, name, rmRoot("/srv/repo"))
		if st, _ := f.answerOn(t, conn); st != want {
			t.Errorf("%q: %v, want %v", name, st, want)
		}
	}
}

// The bit and its scope: no other runner bit opens it, a runner on an unbound
// key needs it global, one on a key bound to a task needs that task in scope.
func TestRootsEditAuthority(t *testing.T) {
	const others = protocol.Capability_RunnerEnroll | protocol.Capability_RunnerAdmin | protocol.Capability_RunnerMaint | protocol.Capability_RunnerView
	for _, tc := range []struct {
		name       string
		caps       protocol.Capability
		scope      authority.Scope
		free, mine bool // reached: the runner on an unbound key, the one bound to the caller
	}{
		{"no-bit", others, authority.Scope{Base: protocol.ScopeBase_Global}, false, false},
		{"subtree", protocol.Capability_RunnerEdit, authority.DefaultScope(), false, true},
		{"global", protocol.Capability_RunnerEdit, authority.Scope{Base: protocol.ScopeBase_Global}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRootsFixture(t)
			f.h.RootsEditWait = time.Millisecond
			conn := maintainer(t, f.h, tc.caps, tc.scope)
			task := f.h.lookupPrincipal(conn.ConnectionID())
			free := f.addEditable(t, "ws:10.0.0.1:7001-1", "0a", f.newKey(t, "free"))
			bound, _, _ := ed25519.GenerateKey(nil)
			if _, err := f.keys.Enroll(RunnerKeyRecord{Key: bound, Label: "mine", Bound: []protocol.TaskID{task}}); err != nil {
				t.Fatal(err)
			}
			mine := f.addEditable(t, "ws:10.0.0.2:7001-1", "0b", bound)
			f.n.reg.mu.Lock()
			f.n.reg.runners[mine.ID].Bound = map[string]struct{}{hex.EncodeToString(task.Id[:]): {}}
			f.n.reg.mu.Unlock()
			for _, x := range []struct {
				e    RunnerEntry
				want bool
			}{{free, tc.free}, {mine, tc.mine}} {
				f.ask(t, conn, x.e.Identity.Hex(), rmRoot("/srv/repo"))
				if got := len(editsSentTo(x.e.Conn)) == 1; got != x.want {
					t.Errorf("runner %s: sent %v, want %v", x.e.Hostname, got, x.want)
				}
			}
		})
	}
}

package runner

import (
	"context"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// This runner's file_and_forward_routes
// (docs/superpowers/specs/2026-12-31-runner-data-routes-design.md). The whole
// path is in integration's TestDataRouteSettingE2E.

func TestDataRoutesInTheRootsFile(t *testing.T) {
	for _, p := range []protocol.DataRoutePolicy{protocol.DataRoutesAny, protocol.DataRoutesNoDirect, protocol.DataRoutesNoSplice} {
		c, err := ParseRootsConfig([]byte(`{"file_and_forward_routes":"` + p.String() + `","roots":[{"path":"/a"}]}`))
		if err != nil || c.DataRoutes != p {
			t.Fatalf("%v: read %v, %v", p, c.DataRoutes, err)
		}
		rc := RunnerConfigOf(c, "")
		if rc.DataRoutes() != p || !rc.DataRoutesKnown() {
			t.Fatalf("%v: the server is told %v, known=%v", p, rc.DataRoutes(), rc.DataRoutesKnown())
		}
	}
	if c, err := ParseRootsConfig([]byte(`{"roots":[{"path":"/a"}]}`)); err != nil || c.DataRoutes != protocol.DataRoutesAny {
		t.Fatalf("no key: %v, %v", c.DataRoutes, err)
	}
	// A word that is none of them must not read as "any".
	for _, w := range []string{"", "nosplice", "Any", "forwarded-only"} {
		if _, err := ParseRootsConfig([]byte(`{"file_and_forward_routes":"` + w + `","roots":[{"path":"/a"}]}`)); err == nil || !strings.Contains(err.Error(), "no-splice") {
			t.Errorf("%q: %v, want a refusal naming the words", w, err)
		}
	}
}

func TestEditDataRoutes(t *testing.T) {
	edit := func(p protocol.DataRoutePolicy) protocol.RootsEdit {
		e := protocol.RootsEdit{Op: protocol.RootsEditOp_SetDataRoutes}
		e.SetDataRoutes(p)
		return e
	}
	r := newEditRig(t, remoteEdit)
	var ended []protocol.DataRoutePolicy // the setting in use at each call
	hook := func() { ended = append(ended, r.st.Load().DataRoutes) }
	r.st.onDataRoutes.Store(&hook)
	for _, p := range []protocol.DataRoutePolicy{protocol.DataRoutesNoSplice, protocol.DataRoutesNoDirect, protocol.DataRoutesAny} {
		ended = nil
		if res := r.w.Edit(edit(p), "operator"); res.Status != protocol.RootsEditStatus_Done {
			t.Fatalf("%v: %v %s", p, res.Status, res.Message)
		}
		if r.config(t).DataRoutes != p || r.st.Load().DataRoutes != p || r.sent[len(r.sent)-1].DataRoutes() != p {
			t.Fatalf("%v: file %v, in use %v, told the server %v", p, r.config(t).DataRoutes, r.st.Load().DataRoutes, r.sent[len(r.sent)-1].DataRoutes())
		}
		if len(ended) != 1 || ended[0] != p {
			t.Fatalf("%v: forwards were checked against %v, want once against the new setting", p, ended)
		}
	}
	// Another edit keeps it.
	r.w.Edit(edit(protocol.DataRoutesNoSplice), "")
	r.done(t, maxEdit(3))
	if r.config(t).DataRoutes != protocol.DataRoutesNoSplice {
		t.Fatalf("max-tasks dropped the setting:\n%s", r.bytes(t))
	}
	newEditRig(t, "").refused(t, edit(protocol.DataRoutesNoSplice), stClosed, `"remote_edit": true`)
}

func routesSession(p protocol.DataRoutePolicy) (*Session, *mockSender) {
	ms := &mockSender{}
	c := rootsAt("/a")
	c.DataRoutes = p
	reg := NewTaskRegistry()
	reg.setSender(ms)
	return &Session{Sender: ms, reg: reg, rootsState: NewRootsState(c, 1), ServerCID: testServerCID(1)}, ms
}

// A punch target is what asks for direct: no-direct refuses it, and keeps no
// grant.
func TestAuthorizeRefusesDirect(t *testing.T) {
	for _, tc := range []struct {
		p      protocol.DataRoutePolicy
		direct bool
		want   protocol.AuthorizeDataPlaneStatus
	}{
		{protocol.DataRoutesNoDirect, true, protocol.AuthorizeDataPlaneStatus_RouteRefused},
		{protocol.DataRoutesNoDirect, false, protocol.AuthorizeDataPlaneStatus_Ok},
		{protocol.DataRoutesNoSplice, true, protocol.AuthorizeDataPlaneStatus_Ok},
	} {
		s, _ := routesSession(tc.p)
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // no punching
		req := protocol.AuthorizeDataPlaneRequest{SlotId: 0x20, Grant: liveGrant(5)}
		if tc.direct {
			req.PunchTarget = protocol.ConnIDFromObjproto(objproto.NewConnectionID("udp", netip.MustParseAddrPort("127.0.0.1:9"), 0x20))
		}
		var got protocol.AuthorizeDataPlaneStatus
		handleAuthorizeDataPlane(ctx, slog.Default(), s, nil, req, func(r protocol.AuthorizeDataPlaneResponse) error { got = r.Status; return nil })
		if got != tc.want {
			t.Errorf("%v direct=%v: %v, want %v", tc.p, tc.direct, got, tc.want)
		}
		kept := s.ensureGrants().Validate([16]byte{5}, liveGrant(5).TaskId, protocol.TaskControlKind_ListFiles, 0, time.Now()) == protocol.ClientHelloStatus_Ok
		if kept != (tc.want == protocol.AuthorizeDataPlaneStatus_Ok) {
			t.Errorf("%v direct=%v: grant kept=%v", tc.p, tc.direct, kept)
		}
	}
}

func forwardGrant(id byte, fwd uint64) protocol.DataPlaneGrant {
	g := liveGrant(id)
	g.Kind = protocol.TaskControlKind_RegisterPortForward
	g.SetForward(protocol.RunnerOpenPortForwardRequest{ForwardId: fwd})
	return g
}

// One forward, one connection; and nothing is claimed once the server
// connection that could end it is gone.
func TestForwardGrantIsClaimedOnce(t *testing.T) {
	s := newGrantStore()
	s.Insert(forwardGrant(1, 11), 0x21, 0)
	s.Insert(forwardGrant(2, 12), 0x22, 0)
	closed := 0
	if !s.ClaimForward([16]byte{1}, func() { closed++ }) {
		t.Fatal("the first connection was refused")
	}
	if s.ClaimForward([16]byte{1}, func() {}) || s.ClaimForward([16]byte{9}, func() {}) {
		t.Fatal("a second connection, or an unknown grant, was taken")
	}
	if ids := s.endForwards(func(id uint64, _ bool) bool { return id == 11 }); len(ids) != 1 || ids[0] != 11 || closed != 1 {
		t.Fatalf("ending forward 11: %v, closed %d", ids, closed)
	}
	s.endForwards(nil)
	s.Insert(forwardGrant(3, 13), 0x23, 0)
	if s.ClaimForward([16]byte{2}, func() {}) || s.ClaimForward([16]byte{3}, func() {}) {
		t.Fatal("a forward was claimed after the server connection ended")
	}
}

// The server connection ended (RunHandle.Close -> releaseForwardState): a forward
// on a connection of its own ends too, since nobody could withdraw it any more.
func TestForwardOnItsOwnConnectionEndsWithTheServers(t *testing.T) {
	s, _ := routesSession(protocol.DataRoutesAny)
	s.ensureGrants().insert(forwardGrant(1, 11), 0x21, 0, true)
	closed := 0
	if !s.ensureGrants().ClaimForward([16]byte{1}, func() { closed++ }) {
		t.Fatal("the connection was refused")
	}
	s.releaseForwardState()
	if closed != 1 {
		t.Fatalf("closed %d times, want 1", closed)
	}
}

// What a changed setting ends, by route; a file transfer's grant is no forward.
func TestSettingEndsTheForwardsItRefuses(t *testing.T) {
	for _, tc := range []struct {
		p    protocol.DataRoutePolicy
		want []uint64
	}{
		{protocol.DataRoutesAny, nil},
		{protocol.DataRoutesNoDirect, []uint64{12}},
		{protocol.DataRoutesNoSplice, nil}, // no spliced one stands here
	} {
		s, ms := routesSession(tc.p)
		g := s.ensureGrants()
		g.insert(forwardGrant(1, 11), 0x21, 0, false)
		g.insert(forwardGrant(2, 12), 0x22, 0, true)
		g.insert(liveGrant(3), 0x23, 0, true)
		s.endRefusedForwards()
		var got []uint64
		for _, b := range ms.sent {
			var m protocol.RunnerMessage
			if _, err := m.Decode(b[1:]); err != nil || m.ForwardEnded() == nil {
				t.Fatalf("%v: sent %v %v", tc.p, m.Kind, err)
			}
			got = append(got, m.ForwardEnded().ForwardId)
			if !strings.Contains(string(m.ForwardEnded().Detail), tc.p.String()) {
				t.Errorf("%v: the reason is %q", tc.p, m.ForwardEnded().Detail)
			}
		}
		if len(got) != len(tc.want) || len(got) == 1 && got[0] != tc.want[0] {
			t.Errorf("%v: ended %v, want %v", tc.p, got, tc.want)
		}
		if g.Validate([16]byte{3}, liveGrant(3).TaskId, protocol.TaskControlKind_ListFiles, 0, time.Now()) != protocol.ClientHelloStatus_Ok {
			t.Errorf("%v: a file transfer's grant went with the forwards", tc.p)
		}
	}
}

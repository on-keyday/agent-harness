package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// Port forwards on a data plane, and what the server answers for a runner's
// file_and_forward_routes
// (docs/superpowers/specs/2026-12-31-runner-data-routes-design.md). The bytes
// are in integration's TestForwardRoutesE2E.

const (
	viaSplice    = protocol.DataPlaneRoute_Splice
	viaForwarded = protocol.DataPlaneRoute_Forwarded
	viaDirect    = protocol.DataPlaneRoute_Direct

	fwdLink = protocol.PortForwardDirection_Link
	fwdIP   = protocol.ForwardProtocol_Ip
)

type routesEnv struct {
	*condGateEnv
	grants []protocol.DataPlaneGrant
	direct []bool
	ended  []uint16 // slots whose forwarding entry was removed
	// offer goes with the next registrations; lastAttempt is a test's own.
	offer       *protocol.DirectOffer
	lastAttempt [16]byte
}

// newRoutesEnv is a caller and its running child on a runner with setting p;
// both connections are on transport.
func newRoutesEnv(t *testing.T, transport string, p protocol.DataRoutePolicy, known bool) *routesEnv {
	t.Helper()
	e := &routesEnv{condGateEnv: newForwardPlaceEnv(t)}
	e.runner.id = objproto.MustParseConnectionID(transport + ":127.0.0.1:9720-2")
	client := &fakeConn{id: objproto.MustParseConnectionID(transport + ":127.0.0.1:9721-1")}
	e.h.recordIdentity(client.id, e.h.connGenOf(client.id), gate.TaskIdentity(hexToTaskID(t, e.caller), [32]byte{}))
	e.conn, e.cid = client, client.id
	e.setCaps(fwdBoth | protocol.Capability_ForwardTap)
	e.h.Registry.mu.Lock()
	r := e.h.Registry.runners[tcid("runner-1")]
	r.DataRoutes, r.DataRoutesKnown = p, known
	e.h.Registry.mu.Unlock()
	e.h.SetupDataPlane = func(_ context.Context, _ objproto.ConnectionID, _ *RunnerEntry, g protocol.DataPlaneGrant, path directPath, _ string) (uint16, *protocol.DirectAnswer, error) {
		e.grants, e.direct = append(e.grants, g), append(e.direct, path.direct)
		return 77, nil, nil
	}
	e.h.EndForwardPlane = func(_ objproto.ConnectionID, slot uint16) { e.ended = append(e.ended, slot) }
	return e
}

func (e *routesEnv) register(t *testing.T, dir protocol.PortForwardDirection, proto protocol.ForwardProtocol, route protocol.DataPlaneRoute) protocol.RegisterPortForwardResponse {
	t.Helper()
	resp := e.ask(t, dir, proto, route)
	if resp.RegisterPortForward() == nil {
		t.Fatalf("answered %v", resp.Kind)
	}
	return *resp.RegisterPortForward()
}

func (e *routesEnv) ask(t *testing.T, dir protocol.PortForwardDirection, proto protocol.ForwardProtocol, route protocol.DataPlaneRoute) protocol.TaskControlResponse {
	t.Helper()
	ctrl := newRecordingBidiStream(777)
	t.Cleanup(func() { ctrl.CloseBoth() }) //nolint:errcheck
	e.conn.nextBidi = ctrl
	rf := protocol.RegisterPortForwardRequest{TaskId: e.tid, Direction: dir, Protocol: proto, TargetPort: 8050, BindPort: 9050, Route: route}
	rf.SetTargetHost([]byte("target"))
	rf.SetBindAddr([]byte("127.0.0.2"))
	if proto == protocol.ForwardProtocol_Ip {
		rf.SetLink(testLinkConfig(t, "10.200.0.1/30", "10.200.0.2"))
	}
	if e.offer != nil {
		rf.SetDirectOfferPresent(true)
		rf.SetDirectOffer(*e.offer)
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RegisterPortForward, RequestId: 1}}
	req.SetRegisterPortForward(rf)
	// Answer the place question as the runner would.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, pf := range e.h.pforwards().list() {
				e.h.pforwards().signalSetup(pf.forwardID, true, "")
			}
		}
	}()
	e.handleAnswered(t, req)
	return lastTaskControlResponse(t, e.conn)
}

func routesText(d protocol.DataRoutes) string {
	var out []string
	for _, x := range []struct {
		ok   bool
		name string
	}{{d.BySetting(), "setting:"}, {d.SpliceOk(), "splice"}, {d.ForwardedOk(), "forwarded"}, {d.DirectOk(), "direct"}} {
		if x.ok {
			out = append(out, x.name)
		}
	}
	return strings.Join(out, " ")
}

// Every refusal says whether the setting made it and which routes are left; no
// refusal registers anything or reaches the runner.
func TestForwardRouteRefusals(t *testing.T) {
	anyR, noDirect, noSplice := protocol.DataRoutesAny, protocol.DataRoutesNoDirect, protocol.DataRoutesNoSplice
	ip := protocol.ForwardProtocol_Ip
	for _, tc := range []struct {
		name      string
		transport string
		p         protocol.DataRoutePolicy
		known     bool
		proto     protocol.ForwardProtocol
		route     protocol.DataPlaneRoute
		left, why string
	}{
		{"no-splice refuses splice", "udp", noSplice, true, fwdTC, viaSplice, "setting: forwarded direct", "file_and_forward_routes"},
		{"the same over ws", "ws", noSplice, true, fwdTC, viaSplice, "setting: forwarded", "file_and_forward_routes"},
		{"no-direct refuses direct", "udp", noDirect, true, fwdUD, viaDirect, "setting: splice forwarded", "file_and_forward_routes"},
		{"direct over ws", "ws", anyR, true, fwdTC, viaDirect, "splice forwarded", "both ends on udp"},
		{"a runner from before it", "udp", anyR, false, fwdTC, viaForwarded, "splice", "update it, or try again"},
		{"a link on no-splice", "udp", noSplice, true, ip, viaSplice, "setting: forwarded direct", "file_and_forward_routes"},
		{"a link, direct over ws", "ws", anyR, true, ip, viaDirect, "splice forwarded", "both ends on udp"},
		{"a link, a runner from before it", "udp", anyR, false, ip, viaDirect, "splice", "update it, or try again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newRoutesEnv(t, tc.transport, tc.p, tc.known)
			dir := fwdL
			if tc.proto == ip {
				dir = protocol.PortForwardDirection_Link
				e.setCaps(protocol.Capability_ForwardLink)
			}
			r := e.register(t, dir, tc.proto, tc.route)
			if r.Status != protocol.OpenPortForwardStatus_RouteUnavailable || routesText(r.Routes) != tc.left || !strings.Contains(string(r.Detail), tc.why) {
				t.Fatalf("%v, left %q, %q; want route_unavailable, %q, naming %q", r.Status, routesText(r.Routes), r.Detail, tc.left, tc.why)
			}
			if len(e.h.pforwards().list()) != 0 || len(e.grants) != 0 || len(e.runner.Sent()) != 0 {
				t.Fatalf("a refusal left %d rows, %d grants, %d messages to the runner", len(e.h.pforwards().list()), len(e.grants), len(e.runner.Sent()))
			}
		})
	}
}

// A forward on a data plane: the grant carries the registration, the runner's
// half of the address pair only, and the row reads as not seen here.
func TestForwardOnADataPlane(t *testing.T) {
	for _, tc := range []struct {
		dir   protocol.PortForwardDirection
		proto protocol.ForwardProtocol
		route protocol.DataPlaneRoute
	}{{fwdL, fwdTC, viaForwarded}, {fwdL, fwdUD, viaDirect}, {fwdR, fwdTC, viaDirect}, {fwdR, fwdUD, viaForwarded},
		{fwdLink, fwdIP, viaForwarded}, {fwdLink, fwdIP, viaDirect}} {
		t.Run(tc.dir.String()+" "+tc.proto.String()+" "+tc.route.String(), func(t *testing.T) {
			e := newRoutesEnv(t, "udp", protocol.DataRoutesAny, true)
			if tc.dir == fwdLink {
				if resp := e.ask(t, tc.dir, tc.proto, tc.route); resp.PermissionDenied() == nil || len(e.grants) != 0 {
					t.Fatalf("a link without forward_link: %v, %d grants", resp.Kind, len(e.grants))
				}
				e.setCaps(protocol.Capability_ForwardLink | protocol.Capability_ForwardTap)
			}
			r := e.register(t, tc.dir, tc.proto, tc.route)
			if r.Status != protocol.OpenPortForwardStatus_Ok || r.SlotId != 77 || r.GrantId == ([16]byte{}) || len(e.grants) != 1 {
				t.Fatalf("%+v, %d grants", r, len(e.grants))
			}
			if (r.RunnerCid.TransportLen != 0) != (tc.route == viaDirect) || e.direct[0] != (tc.route == viaDirect) {
				t.Fatalf("route %v: the runner's address %+v, direct=%v", tc.route, r.RunnerCid, e.direct[0])
			}
			f := e.grants[0].Forward()
			if e.grants[0].Kind != protocol.TaskControlKind_RegisterPortForward || f == nil || f.ForwardId != r.ForwardId || f.Direction != tc.dir || f.Protocol != tc.proto {
				t.Fatalf("grant %+v forward %+v", e.grants[0], f)
			}
			if tc.dir == fwdL && (string(f.RemoteHost) != "target" || f.RemotePort != 8050 || len(f.BindAddr) != 0 || f.BindPort != 0) ||
				tc.dir == fwdR && (string(f.BindAddr) != "127.0.0.2" || f.BindPort != 9050 || len(f.RemoteHost) != 0 || f.RemotePort != 0) {
				t.Fatalf("the grant's addresses: %+v", f)
			}
			if want := testLinkConfig(t, "10.200.0.1/30", "10.200.0.2"); tc.dir == fwdLink {
				if l := f.Link(); l == nil || l.RunnerPrefix() != want.RunnerPrefix() || l.Mtu != want.Mtu {
					t.Fatalf("the grant's link: %+v", l)
				}
				if n := len(e.toRunner(t, protocol.RunnerRequestType_PrepareForward)); n != 0 {
					t.Fatal("the runner was asked where the task's agent runs, and a link is on the host")
				}
			}
			tap := e.h.handleOpenForwardTap(e.conn, &protocol.OpenForwardTapRequest{ForwardId: r.ForwardId}, pOf(e.h, e.cid))
			if tap.Status != protocol.OpenForwardTapStatus_NotReadHere || tap.StreamId != 0 {
				t.Fatalf("tap: %+v", tap)
			}
			// Bytes for it are not taken here either.
			if op := e.openPlace(t, r.ForwardId, false).OpenPortForward(); tc.dir == fwdL && op.Status != protocol.OpenPortForwardStatus_RouteUnavailable {
				t.Fatalf("a spliced connection on it: %v", op.Status)
			}
			if len(e.ended) != 0 {
				t.Fatal("the entry was removed under a live forward")
			}
			sent := len(e.runner.Sent())
			if !e.kill(t, r.ForwardId) {
				t.Fatal("not killed")
			}
			if len(e.ended) != 1 || e.ended[0] != 77 {
				t.Fatalf("forwarding entries removed: %v, want slot 77", e.ended)
			}
			closes := e.toRunner(t, protocol.RunnerRequestType_ClosePortForward)
			if len(e.runner.Sent()) == sent || len(closes) != 1 || closes[0].ClosePortForward().ForwardId != r.ForwardId {
				t.Fatalf("closes sent to the runner: %+v", closes)
			}
		})
	}
}

// A runner that does not report the setting is from before links followed the
// path, and takes mtu 1100 only.
func TestLinkToAnOldRunnerHasAFixedMTU(t *testing.T) {
	for known, want := range map[bool]uint16{true: protocol.IpLinkFollowPath, false: protocol.IpLinkBaseMTU} {
		e := newRoutesEnv(t, "udp", protocol.DataRoutesAny, known)
		e.setCaps(protocol.Capability_ForwardLink)
		r := e.register(t, fwdLink, fwdIP, protocol.DataPlaneRoute_Splice)
		opens := e.toRunner(t, protocol.RunnerRequestType_OpenPortForward)
		if r.Status != protocol.OpenPortForwardStatus_Ok || len(opens) != 1 || opens[0].OpenPortForward().Link() == nil {
			t.Fatalf("known=%v: %+v, %d opens", known, r, len(opens))
		}
		if got := opens[0].OpenPortForward().Link().Mtu; got != want {
			t.Errorf("known=%v: the runner is sent mtu %d, want %d", known, got, want)
		}
	}
}

func (e *routesEnv) kill(t *testing.T, id uint64) bool {
	t.Helper()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_KillPortForward, RequestId: 3}}
	req.SetKillPortForward(protocol.KillPortForwardRequest{ForwardId: id})
	e.h.Handle(e.conn, encodeTaskControlRequest(t, req))
	_, there := e.h.pforwards().get(id)
	return !there
}

// What a narrowing `caps set`, a revoked credential and a lost client all come
// to: the client's connection to the server ends. A forward whose bytes never
// crossed that connection ends with it all the same, and the runner is told.
func TestClientConnectionEndEndsAForwardOnADataPlane(t *testing.T) {
	for _, route := range []protocol.DataPlaneRoute{viaForwarded, viaDirect} {
		e := newRoutesEnv(t, "udp", protocol.DataRoutesAny, true)
		e.setCaps(fwdBoth | protocol.Capability_ForwardLink)
		r, l := e.register(t, fwdL, fwdTC, route), e.register(t, fwdLink, fwdIP, route)
		pf, ok := e.h.pforwards().get(r.ForwardId)
		if _, lok := e.h.pforwards().get(l.ForwardId); !ok || !lok {
			t.Fatalf("%v: %+v, link %+v", route, r, l)
		}
		e.h.ConnectionEnded(e.cid, pf.clientGen)
		if ok = len(e.h.pforwards().list()) != 0; ok || len(e.ended) != 2 || len(e.toRunner(t, protocol.RunnerRequestType_ClosePortForward)) != 2 {
			t.Fatalf("%v: still listed=%v, entries removed %v, closes %d", route, ok, e.ended, len(e.toRunner(t, protocol.RunnerRequestType_ClosePortForward)))
		}
	}
}

// The message that ends a forward at the runner may be lost, and on these routes
// nothing else ends it. On splice the server stops carrying the bytes itself.
func TestTheEndOfAForwardOnADataPlaneIsRepeated(t *testing.T) {
	defer func(d []time.Duration) { closePortForwardRepeats = d }(closePortForwardRepeats)
	closePortForwardRepeats = []time.Duration{time.Millisecond, 2 * time.Millisecond}
	for route, want := range map[protocol.DataPlaneRoute]int{protocol.DataPlaneRoute_Splice: 1, viaForwarded: 3, viaDirect: 3} {
		e := newRoutesEnv(t, "udp", protocol.DataRoutesAny, true)
		r := e.register(t, fwdR, fwdTC, route)
		if !e.kill(t, r.ForwardId) {
			t.Fatalf("%v: not killed", route)
		}
		time.Sleep(100 * time.Millisecond)
		closes := e.toRunner(t, protocol.RunnerRequestType_ClosePortForward)
		if len(closes) != want {
			t.Errorf("%v: told %d times, want %d", route, len(closes), want)
		}
		for _, c := range closes {
			if c.ClosePortForward().ForwardId != r.ForwardId {
				t.Errorf("%v: closed %d", route, c.ClosePortForward().ForwardId)
			}
		}
	}
}

// A file route refused by the setting is refused for splice too, and says
// what is left.
func TestFileRouteFollowsTheSetting(t *testing.T) {
	e := newRoutesEnv(t, "udp", protocol.DataRoutesNoSplice, true)
	e.setCaps(protocol.Capability_FileRead)
	ask := func(route protocol.DataPlaneRoute) *protocol.ListFilesResponse {
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ListFiles, RequestId: 4}}
		req.SetListFiles(protocol.ListFilesRequest{TaskId: e.tid, Route: route})
		e.handleAnswered(t, req)
		r := lastTaskControlResponse(t, e.conn)
		return r.ListFiles()
	}
	if r := ask(viaSplice); r.Status != protocol.ListFilesStatus_RouteUnavailable || routesText(r.Routes) != "setting: forwarded direct" {
		t.Fatalf("splice: %v, left %q", r.Status, routesText(r.Routes))
	}
	if r := ask(viaForwarded); r.Status != protocol.ListFilesStatus_Ok || len(e.grants) != 1 {
		t.Fatalf("forwarded: %v, %d grants", r.Status, len(e.grants))
	}
}

// The setting reaches the row a client reads, and an edit of it goes only to a
// runner that knows it.
func TestDataRoutesOnTheRunnerRow(t *testing.T) {
	f := newRootsFixture(t)
	e := f.addEditable(t, "ws:10.0.0.1:7001-1", "0a", f.newKey(t, "gate"))
	edit := protocol.RootsEdit{Op: protocol.RootsEditOp_SetDataRoutes}
	edit.SetDataRoutes(protocol.DataRoutesNoSplice)

	before := keyVerbConn(f.h)
	f.ask(t, before, "gate", edit)
	if st, _ := f.answerOn(t, before); st != protocol.RootsEditStatus_Unsupported || len(editsSentTo(e.Conn)) != 0 {
		t.Fatalf("a runner without the setting: %v, %d sent", st, len(editsSentTo(e.Conn)))
	}
	if _, known := rowRoutes(f, e); known {
		t.Fatal("the row claims a setting the runner never sent")
	}

	rc := protocol.RunnerConfig{MaxTasks: 1}
	rc.SetDataRoutes(protocol.DataRoutesNoDirect)
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_RunnerConfig}
	m.SetRunnerConfig(rc)
	f.rh.Handle(e.Conn, encodeRunnerMessage(t, m))
	if p, known := rowRoutes(f, e); !known || p != protocol.DataRoutesNoDirect {
		t.Fatalf("row %v known=%v", p, known)
	}

	after := keyVerbConn(f.h)
	f.ask(t, after, "gate", edit)
	eventually(t, "the edit at the runner", func() bool { return len(editsSentTo(e.Conn)) == 1 })
	sent := editsSentTo(e.Conn)[0]
	if sent.Edit.DataRoutes() != protocol.DataRoutesNoSplice {
		t.Fatalf("the runner was asked for %v", sent.Edit.DataRoutes())
	}
	f.answer(t, e.Conn, sent.RequestId, protocol.RootsEditResult{Status: protocol.RootsEditStatus_Done})
	if st, _ := f.answerOn(t, after); st != protocol.RootsEditStatus_Done {
		t.Fatalf("%v", st)
	}
}

func rowRoutes(f *rootsFixture, e RunnerEntry) (protocol.DataRoutePolicy, bool) {
	got, _ := f.n.reg.Get(e.ID)
	row := toRunnerInfo(got)
	return row.DataRoutes()
}

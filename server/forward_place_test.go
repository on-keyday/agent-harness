package server

import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A forward's place picks the bit (2026-12-23-forward-place-design.md, F2):
// forward_local / forward_remote put the runner's end where the task's agent
// runs, forward_local_host / forward_remote_host on the runner's host, and none
// admits another.

const (
	fwdL  = protocol.PortForwardDirection_Local
	fwdR  = protocol.PortForwardDirection_Remote
	fwdTC = protocol.ForwardProtocol_Tcp
	fwdUD = protocol.ForwardProtocol_Udp
)

func newForwardPlaceEnv(t *testing.T) *condGateEnv {
	t.Helper()
	e := newCondGateEnv(t, nil)
	e.h.Tasks.mu.Lock()
	e.h.Tasks.tasks[e.target].AgentProfile = "boxed"
	e.h.Tasks.mu.Unlock()
	return e
}

func (e *condGateEnv) setCaps(caps protocol.Capability, overrides ...authority.ScopeOverride) {
	e.h.Tasks.mu.Lock()
	defer e.h.Tasks.mu.Unlock()
	e.h.Tasks.tasks[e.caller].Capabilities = caps
	e.h.Tasks.tasks[e.caller].Scope = authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: overrides}
}

// toRunner is the requests of one kind the runner got.
func (e *condGateEnv) toRunner(t *testing.T, kind protocol.RunnerRequestType) []protocol.RunnerRequest {
	t.Helper()
	var out []protocol.RunnerRequest
	for _, b := range e.runner.Sent() {
		var rr protocol.RunnerRequest
		if err := rr.DecodeExactCopy(b[1:]); err != nil {
			t.Fatal(err)
		}
		if rr.Kind == kind {
			out = append(out, rr)
		}
	}
	return out
}

// registerPlace registers through the whole dispatch and answers the runner's
// setup with ok, or with detail as the reason it is not.
func (e *condGateEnv) registerPlace(t *testing.T, dir protocol.PortForwardDirection, proto protocol.ForwardProtocol, host bool, detail string) *protocol.TaskControlResponse {
	t.Helper()
	ctrl := newRecordingBidiStream(777)
	t.Cleanup(func() { ctrl.CloseBoth() }) //nolint:errcheck
	e.conn.nextBidi = ctrl
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RegisterPortForward, RequestId: 1}}
	rf := protocol.RegisterPortForwardRequest{TaskId: e.tid, Direction: dir, Protocol: proto, TargetPort: 8050, BindPort: 8050}
	rf.SetTargetHost([]byte("127.0.0.1"))
	rf.SetBindAddr([]byte("127.0.0.1"))
	rf.SetHost(host)
	if proto == protocol.ForwardProtocol_Ip {
		rf.SetLink(testLinkConfig(t, "10.200.0.1/30", "10.200.0.2"))
	}
	req.SetRegisterPortForward(rf)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
			for _, pf := range e.h.pforwards().list() {
				e.h.pforwards().signalSetup(pf.forwardID, detail == "", detail)
			}
		}
	}()
	e.handleAnswered(t, req)
	close(stop)
	<-done
	resp := lastTaskControlResponse(t, e.conn)
	return &resp
}

func (e *condGateEnv) openPlace(t *testing.T, fid uint64, host bool) *protocol.TaskControlResponse {
	t.Helper()
	e.conn.nextStreamID, e.runner.nextStreamID = 501, 900
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenPortForward, RequestId: 2}}
	of := protocol.OpenPortForwardRequest{TaskId: e.tid, RemotePort: 8050, ForwardId: fid}
	of.SetRemoteHost([]byte("127.0.0.1"))
	of.SetHost(host)
	req.SetOpenPortForward(of)
	e.h.Handle(e.conn, encodeTaskControlRequest(t, req))
	resp := lastTaskControlResponse(t, e.conn)
	return &resp
}

func wantRegistered(t *testing.T, what string, resp *protocol.TaskControlResponse) uint64 {
	t.Helper()
	r := resp.RegisterPortForward()
	if r == nil || r.Status != protocol.OpenPortForwardStatus_Ok {
		t.Fatalf("%s: %+v, want ok", what, resp)
	}
	return r.ForwardId
}

func TestForwardPlacePicksTheBit(t *testing.T) {
	for _, tc := range []struct {
		dir   protocol.PortForwardDirection
		proto protocol.ForwardProtocol
	}{{fwdL, fwdTC}, {fwdL, fwdUD}, {fwdR, fwdTC}, {fwdR, fwdUD}} {
		for _, host := range []bool{false, true} {
			name := tc.dir.String() + " " + tc.proto.String()
			if host {
				name += " host"
			}
			t.Run(name, func(t *testing.T) {
				e := newForwardPlaceEnv(t)
				own := authority.ForwardCap(tc.dir, host)

				// Every other forward bit together does not admit it.
				e.setCaps((authority.ForwardPortCaps | protocol.Capability_ForwardLink) &^ own)
				wantExecDenied(t, "without its bit", *e.registerPlace(t, tc.dir, tc.proto, host, ""), own)
				if n := len(e.runner.Sent()); n != 0 {
					t.Fatalf("a refused registration sent the runner %d requests", n)
				}

				e.setCaps(own)
				fid := wantRegistered(t, "with its bit", e.registerPlace(t, tc.dir, tc.proto, host, ""))
				rows := e.h.visiblePortForwards(pOf(e.h, e.cid), protocol.TaskID{})
				if len(rows) != 1 || rows[0].Host() != host {
					t.Fatalf("listed %+v, want one row with host=%v", rows, host)
				}
				// Only a -L in the task's place is asked about first.
				if n, want := len(e.toRunner(t, protocol.RunnerRequestType_PrepareForward)), tc.dir == fwdL && !host; (n == 1) != want {
					t.Fatalf("%d prepare_forward sent, want one: %v", n, want)
				}
				if tc.dir == fwdL && tc.proto == fwdTC {
					// The connection's own flag picks the bit again.
					wantExecDenied(t, "open on the other place", *e.openPlace(t, fid, !host), authority.ForwardCap(tc.dir, !host))
					if r := e.openPlace(t, fid, host).OpenPortForward(); r == nil || r.Status != protocol.OpenPortForwardStatus_Ok {
						t.Fatalf("open: %+v", r)
					}
				}
				// The runner is told the flag, and the profile it decides from.
				sent := e.toRunner(t, protocol.RunnerRequestType_OpenPortForward)
				if len(sent) != 1 || sent[0].OpenPortForward().Host() != host || string(sent[0].OpenPortForward().AgentProfile) != "boxed" {
					t.Fatalf("the runner was sent %+v", sent)
				}
			})
		}
	}
}

// Holding both bits does not let a connection use one place through a
// registration of the other, which would be listed as what it is not.
func TestForwardOpenKeepsItsRegistrationsPlace(t *testing.T) {
	e := newForwardPlaceEnv(t)
	e.setCaps(authority.ForwardPortCaps)
	for _, host := range []bool{false, true} {
		fid := wantRegistered(t, "register", e.registerPlace(t, fwdL, fwdTC, host, ""))
		if r := e.openPlace(t, fid, !host).OpenPortForward(); r == nil || r.Status != protocol.OpenPortForwardStatus_NoSuchForward {
			t.Fatalf("open with host=%v on a host=%v registration: %+v, want no_such_forward", !host, host, r)
		}
		if n := len(e.toRunner(t, protocol.RunnerRequestType_OpenPortForward)); n != 0 {
			t.Fatalf("the refused open sent the runner %d requests", n)
		}
	}
}

// A -L whose place the runner cannot reach is refused at registration with the
// runner's reason, and leaves nothing behind. A -R says bind_failed, as ever.
func TestForwardPlaceUnavailable(t *testing.T) {
	const why = `agent profile "boxed" is isolated and declares no forward entry`
	for _, tc := range []struct {
		dir    protocol.PortForwardDirection
		proto  protocol.ForwardProtocol
		status protocol.OpenPortForwardStatus
	}{
		{fwdL, fwdTC, protocol.OpenPortForwardStatus_PlaceUnavailable},
		{fwdL, fwdUD, protocol.OpenPortForwardStatus_PlaceUnavailable},
		{fwdR, fwdTC, protocol.OpenPortForwardStatus_BindFailed},
		{fwdR, fwdUD, protocol.OpenPortForwardStatus_BindFailed},
	} {
		e := newForwardPlaceEnv(t)
		e.setCaps(authority.ForwardPortCaps)
		r := e.registerPlace(t, tc.dir, tc.proto, false, why).RegisterPortForward()
		if r == nil || r.Status != tc.status || !strings.Contains(string(r.Detail), why) {
			t.Errorf("%v %v: %+v, want %v with the reason", tc.dir, tc.proto, r, tc.status)
		}
		if n := len(e.h.pforwards().list()); n != 0 {
			t.Errorf("%v %v: %d rows left", tc.dir, tc.proto, n)
		}
		if tc.dir == fwdL && len(e.toRunner(t, protocol.RunnerRequestType_OpenPortForward)) != 0 {
			t.Errorf("%v %v: the runner was told to open a refused forward", tc.dir, tc.proto)
		}
	}
}

// A tcp -L outlives its runner connection, although the runner was asked about
// its place: the holder that let the answer in is not kept. A udp one, whose
// target the runner holds, does not.
func TestForwardPlaceHolder(t *testing.T) {
	e := newForwardPlaceEnv(t)
	e.setCaps(authority.ForwardPortCaps)
	for proto, held := range map[protocol.ForwardProtocol]bool{fwdTC: false, fwdUD: true} {
		pf, ok := e.h.pforwards().get(wantRegistered(t, "register", e.registerPlace(t, fwdL, proto, false, "")))
		if !ok || (pf.holder() != "") != held {
			t.Errorf("%v -L: held by %q", proto, pf.holder())
		}
	}
}

// Conditions bound the host bits as they bound the two they split from, each
// its own.
func TestForwardHostConditions(t *testing.T) {
	e := newForwardPlaceEnv(t)
	outside := func(t *testing.T, what string, dir protocol.PortForwardDirection, host bool, want protocol.OpenPortForwardStatus) {
		t.Helper()
		if r := e.registerPlace(t, dir, fwdTC, host, "").RegisterPortForward(); r == nil || r.Status != want {
			t.Fatalf("%s: %+v, want %v", what, r, want)
		}
	}
	for _, dir := range []protocol.PortForwardDirection{fwdL, fwdR} {
		cond := func(lo, hi uint16) authority.ScopeOverride {
			return authority.ScopeOverride{Caps: authority.ForwardCap(dir, true), Base: protocol.ScopeBase_Subtree, Cond: portRange(t, lo, hi)}
		}
		e.setCaps(authority.ForwardPortCaps, cond(9000, 9001))
		outside(t, "8050 on the host outside its condition", dir, true, protocol.OpenPortForwardStatus_OutsideCondition)
		outside(t, "8050 in the task's place, unconditioned", dir, false, protocol.OpenPortForwardStatus_Ok)
		e.setCaps(authority.ForwardPortCaps, cond(8050, 8050))
		outside(t, "8050 on the host inside its condition", dir, true, protocol.OpenPortForwardStatus_Ok)
	}
}

// forward ls and forward kill read and stop a row through the bit of its place.
func TestForwardListAndKillFollowThePlace(t *testing.T) {
	for _, dir := range []protocol.PortForwardDirection{fwdL, fwdR} {
		e := newForwardPlaceEnv(t)
		e.setCaps(authority.ForwardPortCaps)
		ids := map[bool]uint64{}
		for _, host := range []bool{false, true} {
			ids[host] = wantRegistered(t, "register", e.registerPlace(t, dir, fwdTC, host, ""))
		}
		for _, host := range []bool{false, true} {
			e.setCaps(authority.ForwardCap(dir, host))
			rows := e.h.visiblePortForwards(pOf(e.h, e.cid), protocol.TaskID{})
			if len(rows) != 1 || rows[0].ForwardId != ids[host] || rows[0].Host() != host {
				t.Fatalf("%v with the bit of host=%v lists %+v", dir, host, rows)
			}
			kill := func(id uint64) *protocol.TaskControlResponse {
				req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_KillPortForward, RequestId: 3}}
				req.SetKillPortForward(protocol.KillPortForwardRequest{ForwardId: id})
				e.h.Handle(e.conn, encodeTaskControlRequest(t, req))
				resp := lastTaskControlResponse(t, e.conn)
				return &resp
			}
			if other, ok := ids[!host]; ok {
				if r := kill(other).KillPortForward(); r == nil || r.Status != protocol.KillPortForwardStatus_NoSuchForward {
					t.Fatalf("%v: killing the other place's forward: %+v", dir, r)
				}
				if _, ok := e.h.pforwards().get(other); !ok {
					t.Fatalf("%v: the refused kill removed the other place's forward", dir)
				}
			}
			if r := kill(ids[host]).KillPortForward(); r == nil || r.Status != protocol.KillPortForwardStatus_Ok {
				t.Fatalf("%v: killing its own place's forward: %+v", dir, r)
			}
			delete(ids, host)
		}
	}
}

// An ip link has no other place: the flag is refused, not dropped.
func TestForwardHostOnALinkIsRefused(t *testing.T) {
	e := newForwardPlaceEnv(t)
	e.setCaps(protocol.Capability_ForwardLink)
	r := e.registerPlace(t, protocol.PortForwardDirection_Link, protocol.ForwardProtocol_Ip, true, "").RegisterPortForward()
	if r == nil || r.Status != protocol.OpenPortForwardStatus_InternalError || !strings.Contains(string(r.Detail), "ip link") {
		t.Fatalf("%+v", r)
	}
	if n := len(e.runner.Sent()); n != 0 {
		t.Fatalf("the runner was sent %d requests", n)
	}
}

// Waiting for a runner that does not answer must not hold the client's receive
// loop, which carries its other streams; and a client that goes meanwhile must
// not leave its row behind.
func TestRegistrationWaitsOffTheReceiveLoop(t *testing.T) {
	for _, dir := range []protocol.PortForwardDirection{fwdL, fwdR} {
		for _, proto := range []protocol.ForwardProtocol{fwdTC, fwdUD} {
			t.Run(dir.String()+" "+proto.String(), func(t *testing.T) {
				e := newForwardPlaceEnv(t)
				e.setCaps(authority.ForwardPortCaps)
				ctrl := newRecordingBidiStream(777)
				e.conn.nextBidi = ctrl
				req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RegisterPortForward, RequestId: 1}}
				rf := protocol.RegisterPortForwardRequest{TaskId: e.tid, Direction: dir, Protocol: proto, TargetPort: 8050, BindPort: 8050}
				rf.SetTargetHost([]byte("127.0.0.1"))
				rf.SetBindAddr([]byte("127.0.0.1"))
				req.SetRegisterPortForward(rf)
				frame := encodeTaskControlRequest(t, req)
				start := time.Now()
				e.h.Handle(e.conn, frame)
				if d := time.Since(start); d > remoteForwardBindTimeout/2 {
					t.Fatalf("Handle held the loop for %v", d)
				}
				clear(frame) // the receive loop reuses its buffer
				rows := e.h.pforwards().list()
				if len(rows) != 1 || len(e.conn.Sent()) != 0 {
					t.Fatalf("%d rows and %d answers while the runner is silent, want 1 and 0", len(rows), len(e.conn.Sent()))
				}
				// The client goes; the runner answers afterwards.
				e.h.ForgetIdentity(e.cid)
				e.h.DropPortForwardsForConn(e.cid, rows[0].clientGen)
				if n := len(e.h.pforwards().list()); n != 0 {
					t.Fatalf("%d rows left for a client that is gone", n)
				}
				for deadline := time.Now().Add(2 * remoteForwardBindTimeout); len(e.conn.Sent()) == 0; time.Sleep(time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("no answer")
					}
					e.h.pforwards().signalSetup(rows[0].forwardID, true, "")
				}
				resp := lastTaskControlResponse(t, e.conn)
				if r := resp.RegisterPortForward(); r == nil || r.Status == protocol.OpenPortForwardStatus_Ok {
					t.Fatalf("a client that is gone was given %+v", resp)
				}
			})
		}
	}
}

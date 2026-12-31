package server

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// The server's part in a direct attempt
// (docs/superpowers/specs/2026-12-31-direct-route-nat-traversal-design.md).

type directEnv struct {
	*routesEnv
	paths []directPath
}

// newDirectEnv is newRoutesEnv, over ws toward the server at both ends, on a
// runner that sent direct_socket.
func newDirectEnv(t *testing.T, p protocol.DataRoutePolicy) *directEnv {
	t.Helper()
	e := &directEnv{routesEnv: newRoutesEnv(t, "ws", p, true)}
	e.setCaps(protocol.Capability_FileRead)
	e.h.Registry.SetDirectSocket(tcid("runner-1"), "")
	e.h.SetupDataPlane = func(_ context.Context, _ objproto.ConnectionID, _ *RunnerEntry, _ protocol.DataPlaneGrant, path directPath, _ string) (uint16, *protocol.DirectAnswer, error) {
		e.paths = append(e.paths, path)
		return 77, &protocol.DirectAnswer{Token: [16]byte{9}}, nil
	}
	return e
}

func (e *directEnv) request(t *testing.T, conn *fakeConn, kind protocol.TaskControlKind, fill func(*protocol.TaskControlRequest)) protocol.TaskControlResponse {
	t.Helper()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: kind, RequestId: 5}}
	fill(req)
	was := e.conn
	e.conn = conn
	defer func() { e.conn = was }()
	e.handleAnswered(t, req)
	return lastTaskControlResponse(t, conn)
}

func (e *directEnv) prepare(t *testing.T, req protocol.PrepareDirectRequest) protocol.PrepareDirectResponse {
	t.Helper()
	r := e.request(t, e.conn, protocol.TaskControlKind_PrepareDirect, func(q *protocol.TaskControlRequest) { q.SetPrepareDirect(req) })
	if r.PrepareDirect() == nil {
		t.Fatalf("answered %v", r.Kind)
	}
	return *r.PrepareDirect()
}

func (e *directEnv) list(t *testing.T, conn *fakeConn, attempt [16]byte) protocol.ListFilesResponse {
	t.Helper()
	r := e.request(t, conn, protocol.TaskControlKind_ListFiles, func(q *protocol.TaskControlRequest) {
		lf := protocol.ListFilesRequest{TaskId: e.tid, Route: viaDirect}
		lf.SetDirectOfferPresent(true)
		lf.SetDirectOffer(protocol.DirectOffer{Attempt: attempt})
		q.SetListFiles(lf)
	})
	return *r.ListFiles()
}

func (e *directEnv) report(t *testing.T, conn *fakeConn, attempt [16]byte, o protocol.DirectOutcome, fid uint64) bool {
	t.Helper()
	r := e.request(t, conn, protocol.TaskControlKind_DirectOutcome, func(q *protocol.TaskControlRequest) {
		q.SetDirectOutcome(protocol.DirectOutcomeRequest{Attempt: attempt, Outcome: o, ForwardId: fid})
	})
	return r.DirectOutcome().Known == 1
}

// operator is another connection, of the operator, from another host.
func (e *directEnv) operator(t *testing.T, cid string) *fakeConn {
	t.Helper()
	c := &fakeConn{id: objproto.MustParseConnectionID(cid)}
	recordOperator(e.h, c.id)
	return c
}

// Who may begin an attempt, and what the runner hears of a refused one:
// nothing.
func TestPrepareDirect(t *testing.T) {
	byTask := func(e *directEnv) protocol.PrepareDirectRequest { return protocol.PrepareDirectRequest{TaskId: e.tid} }
	byRunner := func(*directEnv) protocol.PrepareDirectRequest {
		return protocol.PrepareDirectRequest{RunnerId: testRunnerID("runner-1")}
	}
	bind := func(e *directEnv) { e.h.Registry.BindHeldTask(tcid("runner-1"), e.target) }
	// A task that runs on the runner and is no child of the caller.
	foreign := func(e *directEnv) string {
		id := e.h.Tasks.Create("/r", "f", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
			protocol.RunnerSelector{}, nil, authority.Grant{}, "")
		e.h.Tasks.mu.Lock()
		defer e.h.Tasks.mu.Unlock()
		e.h.Tasks.tasks[id].Status = protocol.TaskStatus_Running
		e.h.Tasks.tasks[id].AssignedTo = testRunnerID("runner-1")
		return id
	}
	for _, tc := range []struct {
		name   string
		p      protocol.DataRoutePolicy
		change func(*directEnv)
		req    func(*directEnv) protocol.PrepareDirectRequest
		want   protocol.PrepareDirectStatus
	}{
		{"file_read over the task", protocol.DataRoutesAny, nil, byTask, protocol.PrepareDirectStatus_Ok},
		{"a forward bit over the task", protocol.DataRoutesAny, func(e *directEnv) { e.setCaps(protocol.Capability_ForwardRemoteHost) }, byTask, protocol.PrepareDirectStatus_Ok},
		{"no bit that names a route", protocol.DataRoutesAny, func(e *directEnv) { e.setCaps(protocol.Capability_Spawn | protocol.Capability_ExecRun) }, byTask, protocol.PrepareDirectStatus_NotFound},
		{"a task out of reach", protocol.DataRoutesAny, nil, func(e *directEnv) protocol.PrepareDirectRequest {
			return protocol.PrepareDirectRequest{TaskId: protocol.TaskID{Id: [16]byte{0xee}}}
		}, protocol.PrepareDirectStatus_NotFound},
		{"a running task that is not the caller's", protocol.DataRoutesAny, nil, func(e *directEnv) protocol.PrepareDirectRequest {
			return protocol.PrepareDirectRequest{TaskId: hexToTaskID(t, foreign(e))}
		}, protocol.PrepareDirectStatus_NotFound},
		{"no-direct", protocol.DataRoutesNoDirect, nil, byTask, protocol.PrepareDirectStatus_Setting},
		{"no-splice", protocol.DataRoutesNoSplice, nil, byTask, protocol.PrepareDirectStatus_Ok},
		{"a runner from before it", protocol.DataRoutesAny, func(e *directEnv) {
			e.h.Registry.mu.Lock()
			e.h.Registry.runners[tcid("runner-1")].DirectSocket = false
			e.h.Registry.mu.Unlock()
		}, byTask, protocol.PrepareDirectStatus_Build},
		{"the runner, with a task there in reach", protocol.DataRoutesAny, bind, byRunner, protocol.PrepareDirectStatus_Ok},
		{"the runner, with none there", protocol.DataRoutesAny, nil, byRunner, protocol.PrepareDirectStatus_NotFound},
		{"the runner, with another's task there", protocol.DataRoutesAny, func(e *directEnv) { e.h.Registry.BindHeldTask(tcid("runner-1"), foreign(e)) }, byRunner, protocol.PrepareDirectStatus_NotFound},
		{"the runner, with no bit", protocol.DataRoutesAny, func(e *directEnv) { bind(e); e.setCaps(protocol.Capability_Spawn) }, byRunner, protocol.PrepareDirectStatus_NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDirectEnv(t, tc.p)
			if tc.change != nil {
				tc.change(e)
			}
			r := e.prepare(t, tc.req(e))
			gathers := e.toRunner(t, protocol.RunnerRequestType_GatherCandidates)
			if r.Status != tc.want {
				t.Fatalf("%v, want %v", r.Status, tc.want)
			}
			if ok := tc.want == protocol.PrepareDirectStatus_Ok; (r.Attempt != [16]byte{}) != ok || len(e.runner.Sent()) != len(gathers) || (len(gathers) == 1) != ok {
				t.Fatalf("attempt %x, %d messages to the runner, %d of them gathers", r.Attempt, len(e.runner.Sent()), len(gathers))
			}
			if r.Status == protocol.PrepareDirectStatus_Ok && gathers[0].GatherCandidates().Attempt != r.Attempt {
				t.Fatal("the runner and the client were told of different attempts")
			}
			if r.RefuseSplice() != (tc.p.RefuseSplice && r.Status != protocol.PrepareDirectStatus_NotFound) {
				t.Fatalf("refuse_splice = %v", r.RefuseSplice())
			}
		})
	}
}

// The runners that offer to observe are told the tokens they answer, and the two
// ends get tokens of their own. The runner of the attempt observes for the
// client and not for itself.
func TestPathObservers(t *testing.T) {
	for _, targetObserves := range []bool{false, true} {
		t.Run(fmt.Sprintf("target observes %v", targetObserves), func(t *testing.T) {
			e := newDirectEnv(t, protocol.DataRoutesAny)
			if targetObserves {
				e.h.Registry.SetDirectSocket(tcid("runner-1"), "runner-1.example:8540")
			}
			conns := map[string]*fakeConn{"runner-1": e.runner}
			for _, n := range []string{"runner-2", "runner-3", "runner-4", "runner-5", "runner-6", "runner-7"} {
				conns[n] = &fakeConn{id: tcid(n)}
				e.h.Registry.Add(&RunnerEntry{ID: tcid(n), Identity: testRunnerID(n), Conn: conns[n]})
				observer := n + ".example:8540"
				if n == "runner-2" {
					observer = ""
				}
				e.h.Registry.SetDirectSocket(tcid(n), observer)
			}
			r := e.prepare(t, protocol.PrepareDirectRequest{TaskId: e.tid})
			gather := e.toRunner(t, protocol.RunnerRequestType_GatherCandidates)[0].GatherCandidates()

			want := map[string][][16]byte{} // the tokens each runner is to answer
			distinct := map[[16]byte]bool{}
			for _, end := range []struct {
				who       string
				observers []protocol.PathObserver
				first     string
			}{
				{"the client", r.Observers, map[bool]string{false: "runner-3", true: "runner-1"}[targetObserves]},
				{"the runner", gather.Observers, "runner-3"},
			} {
				if len(end.observers) != protocol.MaxPathObservers {
					t.Fatalf("%s: %d observers", end.who, len(end.observers))
				}
				for i, o := range end.observers {
					name, _, _ := strings.Cut(string(o.Host), ".")
					if conns[name] == nil || o.Port != 8540 || i == 0 && name != end.first {
						t.Fatalf("%s: observer %d is %q:%d, first wanted %s", end.who, i, o.Host, o.Port, end.first)
					}
					want[name] = append(want[name], o.Token)
					distinct[o.Token] = true
				}
			}
			if len(distinct) != 2*protocol.MaxPathObservers || distinct[[16]byte{}] {
				t.Fatalf("%d distinct tokens", len(distinct))
			}
			for name, c := range conns {
				env := *e.condGateEnv
				env.runner = c
				var got [][16]byte
				for _, ex := range env.toRunner(t, protocol.RunnerRequestType_ExpectPathChecks) {
					if ex.ExpectPathChecks().ForMs == 0 {
						t.Errorf("%s answers for no time", name)
					}
					for _, k := range ex.ExpectPathChecks().Tokens {
						got = append(got, k.Token)
					}
				}
				if !slices.Equal(got, want[name]) {
					t.Errorf("%s was told %x, want %x", name, got, want[name])
				}
			}
		})
	}
}

// An attempt is good for one request, on the connection that prepared it.
func TestDirectOfferIsTakenOnce(t *testing.T) {
	e := newDirectEnv(t, protocol.DataRoutesAny)
	attempt := e.prepare(t, protocol.PrepareDirectRequest{TaskId: e.tid}).Attempt

	other := e.operator(t, "ws:127.0.0.1:9799-1")
	if r := e.list(t, other, attempt); r.Status != protocol.ListFilesStatus_RouteUnavailable || len(e.paths) != 0 {
		t.Fatalf("another connection's attempt: %v, %d set up", r.Status, len(e.paths))
	}
	// A later connection may come from the same address and port.
	if _, ok := e.h.direct.take(attempt, e.cid, e.h.connGenFor(e.conn)+1, time.Now()); ok {
		t.Fatal("a later connection on the same id took the attempt")
	}
	r := e.list(t, e.conn, attempt)
	if r.Status != protocol.ListFilesStatus_Ok || r.Direct.Token != [16]byte{9} || r.SlotId != 77 || r.Mtu != 0 || r.RunnerCid.TransportLen != 0 {
		t.Fatalf("%+v", r)
	}
	if len(e.paths) != 1 || e.paths[0].offer == nil || e.paths[0].offer.Attempt != attempt {
		t.Fatalf("set up %+v", e.paths)
	}
	if r := e.list(t, e.conn, attempt); r.Status != protocol.ListFilesStatus_RouteUnavailable || len(e.paths) != 1 {
		t.Fatalf("the same attempt again: %v", r.Status)
	}

	// Prepared for one runner, asked of another.
	attempt = e.prepare(t, protocol.PrepareDirectRequest{TaskId: e.tid}).Attempt
	if err := e.h.takeAttempt(e.conn, &protocol.DirectOffer{Attempt: attempt}, &RunnerEntry{ID: tcid("runner-2")}); err == nil {
		t.Fatal("another runner's attempt was taken")
	}

	// Too old: a minute is what the runner keeps its half for.
	attempt = e.prepare(t, protocol.PrepareDirectRequest{TaskId: e.tid}).Attempt
	e.h.direct.mu.Lock()
	e.h.direct.attempts[attempt].made = time.Now().Add(-2 * directAttemptTTL)
	e.h.direct.mu.Unlock()
	if r := e.list(t, e.conn, attempt); r.Status != protocol.ListFilesStatus_RouteUnavailable {
		t.Fatalf("an old attempt: %v", r.Status)
	}
}

// A client from before offers, over ws, is refused as it was; and one that
// asks for a port forward with an offer gets one over ws, which is refused
// without.
func TestDirectOverWSNeedsAnOffer(t *testing.T) {
	e := newDirectEnv(t, protocol.DataRoutesAny)
	r := e.request(t, e.conn, protocol.TaskControlKind_ListFiles, func(q *protocol.TaskControlRequest) {
		q.SetListFiles(protocol.ListFilesRequest{TaskId: e.tid, Route: viaDirect})
	})
	if r.ListFiles().Status != protocol.ListFilesStatus_RouteUnavailable || len(e.paths) != 0 {
		t.Fatalf("without an offer: %v", r.ListFiles().Status)
	}
	e.setCaps(fwdBoth)
	if r := e.register(t, fwdL, fwdTC, viaDirect); r.Status != protocol.OpenPortForwardStatus_RouteUnavailable {
		t.Fatalf("a forward without an offer: %v", r.Status)
	}
	fid := e.registerDirect(t)
	if len(e.paths) != 1 || e.paths[0].offer == nil {
		t.Fatalf("set up %+v", e.paths)
	}
	// This process forwards nothing for it, so its end removes no entry: the
	// slot may be another grant's.
	if !e.kill(t, fid) || len(e.ended) != 0 {
		t.Fatalf("forwarding entries removed: %v", e.ended)
	}
}

func (e *directEnv) registerDirect(t *testing.T) uint64 {
	t.Helper()
	attempt := e.prepare(t, protocol.PrepareDirectRequest{TaskId: e.tid}).Attempt
	e.offer = &protocol.DirectOffer{Attempt: attempt}
	defer func() { e.offer = nil }()
	r := e.register(t, fwdL, fwdTC, viaDirect)
	if r.Status != protocol.OpenPortForwardStatus_Ok || r.Direct.IsZero() {
		t.Fatalf("a forward with an offer: %+v", r)
	}
	e.lastAttempt = attempt
	return r.ForwardId
}

// The outcome a client reports is kept for its host and that runner, shown to
// others as another host's, and named only to the operator.
func TestDirectOutcome(t *testing.T) {
	e := newDirectEnv(t, protocol.DataRoutesAny)
	host := e.cid.Addr.Addr()
	entry, _ := e.h.Registry.Get(tcid("runner-1"))
	directInfo := func(host netip.Addr, operator bool) protocol.RunnerDirect {
		rows := []protocol.RunnerInfo{toRunnerInfo(entry)}
		e.h.fillDirect(rows, objproto.NewConnectionID("ws", netip.AddrPortFrom(host, 1), 1), operator)
		return rows[0].Direct
	}
	if d := directInfo(host, true); !d.HasSocket() || d.OutcomePresent() {
		t.Fatalf("before any attempt: %+v", d)
	}
	attempt := e.prepare(t, protocol.PrepareDirectRequest{TaskId: e.tid}).Attempt
	ok := protocol.DirectOutcome{Result: protocol.DirectResult_Ok, Kind: protocol.CandidateKind_Observed, RttUs: 9000}
	if e.report(t, e.conn, attempt, ok, 0) {
		t.Fatal("an outcome of an attempt no request used")
	}
	e.list(t, e.conn, attempt)
	if e.report(t, e.operator(t, "ws:127.0.0.1:9798-1"), attempt, ok, 0) {
		t.Fatal("another connection's outcome was taken")
	}
	if !e.report(t, e.conn, attempt, ok, 0) || e.report(t, e.conn, attempt, ok, 0) {
		t.Fatal("not taken once")
	}
	if d := directInfo(host, false); !d.OutcomePresent() || !d.SameHost() || d.Outcome().Word() != "ok(9ms)" || string(*d.FromHost()) != host.String() {
		t.Fatalf("to its own host: %+v", d)
	}
	elsewhere := objproto.MustParseConnectionID("ws:192.0.2.7:1-1").Addr.Addr()
	if d := directInfo(elsewhere, false); !d.OutcomePresent() || d.SameHost() || len(*d.FromHost()) != 0 {
		t.Fatalf("to another host: %+v", d)
	}
	if d := directInfo(elsewhere, true); string(*d.FromHost()) != host.String() {
		t.Fatalf("to the operator: %+v", d)
	}

	// A forward's row names the path once the client reported it.
	e.setCaps(fwdBoth)
	fid := e.registerDirect(t)
	pf, _ := e.h.pforwards().get(fid)
	row := portForwardInfo(pf)
	if _, there := row.Counter(protocol.ForwardCounterKey_DirectPathKind); there {
		t.Fatal("a path before the client reported one")
	}
	if !e.report(t, e.conn, e.lastAttempt, ok, fid) {
		t.Fatal("not taken")
	}
	row = portForwardInfo(pf)
	kind, _ := row.Counter(protocol.ForwardCounterKey_DirectPathKind)
	if rtt, there := row.Counter(protocol.ForwardCounterKey_DirectPathRttUs); !there || rtt != 9000 || protocol.CandidateKind(kind) != protocol.CandidateKind_Observed {
		t.Fatalf("row: %v %v", kind, rtt)
	}
}

// runner_reach passes the offer on and brings the runner's answer back, from
// that runner alone; a caller whose capability went meanwhile gets nothing.
func TestRunnerReach(t *testing.T) {
	e := newDirectEnv(t, protocol.DataRoutesAny)
	e.h.Registry.BindHeldTask(tcid("runner-1"), e.target)
	reach := func(attempt [16]byte, answer protocol.AuthorizeDataPlaneStatus) protocol.RunnerReachResponse {
		seen := len(e.toRunner(t, protocol.RunnerRequestType_CheckPaths))
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			for ; ; time.Sleep(time.Millisecond) {
				select {
				case <-stop:
					return
				default:
				}
				if asks := e.toRunner(t, protocol.RunnerRequestType_CheckPaths); len(asks) > seen {
					id := asks[seen].CheckPaths().RequestId
					if e.h.direct.awaits(tcid("runner-2"), id) || !e.h.direct.awaits(tcid("runner-1"), id) {
						t.Error("the answer is not awaited from this runner alone")
					}
					a := protocol.CheckPathsResponse{RequestId: id, Status: answer}
					if answer == protocol.AuthorizeDataPlaneStatus_OkDirect {
						a.SetDirect(protocol.DirectAnswer{Token: [16]byte{8}})
					}
					e.h.direct.deliver(a)
					return
				}
			}
		}()
		r := e.request(t, e.conn, protocol.TaskControlKind_RunnerReach, func(q *protocol.TaskControlRequest) {
			q.SetRunnerReach(protocol.RunnerReachRequest{Offer: protocol.DirectOffer{Attempt: attempt}})
		})
		return *r.RunnerReach()
	}
	prepare := func() [16]byte {
		return e.prepare(t, protocol.PrepareDirectRequest{RunnerId: testRunnerID("runner-1")}).Attempt
	}
	if r := reach(prepare(), protocol.AuthorizeDataPlaneStatus_OkDirect); r.Status != protocol.RunnerReachStatus_Ok || r.Direct.Token != [16]byte{8} {
		t.Fatalf("%+v", r)
	}
	if r := reach(prepare(), protocol.AuthorizeDataPlaneStatus_TooManyAttempts); r.Status != protocol.RunnerReachStatus_Failed || !strings.Contains(string(r.Detail), "at once") {
		t.Fatalf("%v %s", r.Status, r.Detail)
	}
	if r := reach(prepare(), protocol.AuthorizeDataPlaneStatus_RouteRefused); r.Status != protocol.RunnerReachStatus_Refused || len(r.Detail) == 0 {
		t.Fatalf("%v %s", r.Status, r.Detail)
	}
	attempt := prepare()
	e.setCaps(protocol.Capability_Spawn)
	asked := len(e.toRunner(t, protocol.RunnerRequestType_CheckPaths))
	if r := reach(attempt, protocol.AuthorizeDataPlaneStatus_OkDirect); r.Status != protocol.RunnerReachStatus_RunnerOffline || len(e.toRunner(t, protocol.RunnerRequestType_CheckPaths)) != asked {
		t.Fatalf("without the capability: %+v", r)
	}
}

// The runner is handed the offer and no punch target, and nothing is forwarded
// for the slot; what it refuses is said in words.
func TestAuthorizeDirect(t *testing.T) {
	s := New(Config{})
	conn := &fakeConn{id: mustParseCID(t, "ws:192.0.2.7:8539-1")}
	entry := &RunnerEntry{Conn: conn}
	for _, tc := range []struct {
		st  protocol.AuthorizeDataPlaneStatus
		why string
	}{{protocol.AuthorizeDataPlaneStatus_OkDirect, ""}, {protocol.AuthorizeDataPlaneStatus_NoDirectSocket, "udp socket"}, {protocol.AuthorizeDataPlaneStatus_Ok, "refused"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		done := make(chan error, 1)
		go func() {
			_, answer, err := s.setupDataPlane(ctx, failingProxies{t: t}, objproto.MustParseConnectionID("ws:192.0.2.1:7-1"), entry,
				mintGrant(protocol.TaskControlKind_ListFiles, 0, protocol.TaskID{Id: [16]byte{3}}, time.Minute),
				directPath{direct: true, offer: &protocol.DirectOffer{Attempt: [16]byte{4}}}, "")
			if err == nil && answer.Token != [16]byte{6} {
				t.Errorf("answer %+v", answer)
			}
			done <- err
		}()
		var req *protocol.AuthorizeDataPlaneRequest
		eventually(t, "the request", func() bool {
			sent := conn.Sent()
			if len(sent) == 0 {
				return false
			}
			var rr protocol.RunnerRequest
			if err := rr.DecodeExactCopy(sent[len(sent)-1][1:]); err != nil || rr.AuthorizeDataPlane() == nil {
				return false
			}
			req = rr.AuthorizeDataPlane()
			return s.awaitsAnswer(conn.id, gate.AnswerAuthorizeDataPlane, uint32(req.SlotId))
		})
		if req.DirectOffer() == nil || req.DirectOffer().Attempt != [16]byte{4} || req.PunchTarget.TransportLen != 0 || req.Mtu() != 0 {
			t.Fatalf("the runner was sent %+v", req)
		}
		m := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_AuthorizeDataPlaneResponse}
		a := protocol.AuthorizeDataPlaneResponse{SlotId: req.SlotId, Status: tc.st}
		if tc.why == "" {
			a.SetDirect(protocol.DirectAnswer{Token: [16]byte{6}})
		}
		m.SetAuthorizeDataPlaneResponse(a)
		s.runnerHandler.Handle(conn, encodeRunnerMessage(t, &m))
		err := <-done
		cancel()
		if (err == nil) != (tc.why == "") || err != nil && !strings.Contains(err.Error(), tc.why) {
			t.Fatalf("%v: %v", tc.st, err)
		}
	}
	if n := s.revokeDataPlaneForTask("03000000000000000000000000000000"); n != 1 {
		t.Fatalf("%d grants remembered, want the accepted one", n)
	}
}

// failingProxies is an endpoint on which forwarding anything is an error.
type failingProxies struct {
	objproto.Endpoint
	t *testing.T
}

func (f failingProxies) SetProxy(objproto.ConnectionID, objproto.ConnectionID) error {
	f.t.Error("a forwarding entry for a direct slot")
	return nil
}

// A runner's direct_socket reaches its entry, and only that says it takes part.
func TestDirectSocketMessage(t *testing.T) {
	f := newRootsFixture(t)
	e := f.addEditable(t, "ws:10.0.0.1:7001-1", "0a", f.newKey(t, "gate"))
	send := func(observer string) RunnerEntry {
		m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_DirectSocket}
		var d protocol.DirectSocket
		d.SetObserver([]byte(observer))
		m.SetDirectSocket(d)
		f.rh.Handle(e.Conn, encodeRunnerMessage(t, m))
		got, _ := f.n.reg.Get(e.ID)
		return got
	}
	if e.DirectSocket {
		t.Fatal("known before it said so")
	}
	if got := send("out.example:8540"); !got.DirectSocket || got.Observer != "out.example:8540" {
		t.Fatalf("%v %q", got.DirectSocket, got.Observer)
	}
	if got := send("0.0.0.0:8540"); !got.DirectSocket || got.Observer != "" {
		t.Fatalf("an address nobody reaches: %v %q", got.DirectSocket, got.Observer)
	}
}

// One connection holds only so many attempts, and hears that apart from a
// runner that is not there.
func TestTooManyAttemptsOfOneConnection(t *testing.T) {
	e := newDirectEnv(t, protocol.DataRoutesAny)
	e.h.Registry.BindHeldTask(tcid("runner-1"), e.target)
	q := protocol.PrepareDirectRequest{RunnerId: testRunnerID("runner-1")}
	for i := range directAttemptsPerConn {
		if r := e.prepare(t, q); r.Status != protocol.PrepareDirectStatus_Ok {
			t.Fatalf("%d: %v", i, r.Status)
		}
	}
	if r := e.prepare(t, q); r.Status != protocol.PrepareDirectStatus_TooManyAttempts {
		t.Fatalf("%v", r.Status)
	}
}

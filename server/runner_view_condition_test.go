package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// runner_view under a runner_set condition (runner-view condition spec): the
// answers about runners of runner-view spec §5.2 and the ones beside them,
// asked by a caller whose grant names keyIn alone, of a runner on keyIn (the
// control) and of one on keyOut.

var (
	keyIn  = ed25519.PublicKey(bytes.Repeat([]byte{0xa1}, 32))
	keyOut = ed25519.PublicKey(bytes.Repeat([]byte{0xb2}, 32))
)

func shownScope(t *testing.T, base protocol.ScopeBase, keys ...ed25519.PublicKey) authority.Scope {
	t.Helper()
	var names []string
	for _, k := range keys {
		names = append(names, authority.RunnerKeyName(k))
	}
	c, err := authority.NewRunnerSetCondition(names)
	if err != nil {
		t.Fatal(err)
	}
	s := authority.Scope{Base: protocol.ScopeBase_Subtree,
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_RunnerView, Base: protocol.ScopeBase_None, Cond: c}}}
	if base == protocol.ScopeBase_Global {
		s.VisBasePresent, s.VisBase = true, base
	}
	return s
}

// limitedCaller is a task holding runner_view (and extra) over scope.
func limitedCaller(t *testing.T, h *TaskHandler, cid string, extra protocol.Capability, scope authority.Scope) objproto.ConnectionID {
	t.Helper()
	id := h.Tasks.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_RunnerView | extra, Scope: scope}, "")
	c := objproto.MustParseConnectionID(cid)
	recordTask(t, h, c, id)
	return c
}

func keyedRunner(name string, key ed25519.PublicKey, roots ...string) *RunnerEntry {
	now := time.Now()
	return &RunnerEntry{ID: tcid(name), Identity: testRunnerID(name), Hostname: "host-" + name, Key: key, AllowedRoots: roots,
		AgentProfiles: []string{"claude"}, OneshotSessions: true, MaxTasks: 1, ActiveTasks: map[string]struct{}{},
		ConnectedAt: now, LastTaskActivity: now, Conn: stubConn{}}
}

// inAndOut registers the two runners on h.
func inAndOut(h *TaskHandler, roots ...string) (in, out *RunnerEntry) {
	in, out = keyedRunner("in", keyIn, roots...), keyedRunner("out", keyOut, roots...)
	h.Registry.Add(in)
	h.Registry.Add(out)
	return in, out
}

func TestRunnerViewIsAllNamedOrNone(t *testing.T) {
	h := newTestHandler(t)
	unread := shownScope(t, 0, keyIn)
	unread.Overrides[0].Cond = &authority.Condition{}
	otherKind := shownScope(t, 0, keyIn)
	otherKind.Overrides[0].Cond = runnerOpsScope(t, 0, opsOn{keyIn, []string{"*"}}).Overrides[0].Cond
	id := h.Tasks.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: shownScope(t, 0, keyIn)}, "")
	without := objproto.MustParseConnectionID("ws:127.0.0.1:9400-9")
	recordTask(t, h, without, id)
	view := func(cid objproto.ConnectionID) gate.RunnerView { return pOf(h, cid).RunnerView() }
	for _, tc := range []struct {
		name                     string
		rv                       gate.RunnerView
		in, out, keyless         bool
		all, limited, holdsNoBit bool
	}{
		{"operator", operatorRunnerView(h), true, true, true, true, false, false},
		{"unconditioned", view(limitedCaller(t, h, "ws:127.0.0.1:9400-1", 0, authority.Scope{})), true, true, true, true, false, false},
		{"one named", view(limitedCaller(t, h, "ws:127.0.0.1:9400-2", 0, shownScope(t, 0, keyIn))), true, false, false, false, true, false},
		{"none named", view(limitedCaller(t, h, "ws:127.0.0.1:9400-3", 0, shownScope(t, 0))), false, false, false, false, true, false},
		{"unreadable condition", view(limitedCaller(t, h, "ws:127.0.0.1:9400-4", 0, unread)), false, false, false, false, true, false},
		{"a condition of another kind", view(limitedCaller(t, h, "ws:127.0.0.1:9400-5", 0, otherKind)), false, false, false, false, true, false},
		{"the override without the bit", view(without), false, false, false, false, false, true},
		{"zero value", gate.RunnerView{}, false, false, false, false, false, true},
	} {
		if a, b, c := tc.rv.Shows(keyIn), tc.rv.Shows(keyOut), tc.rv.Shows(nil); a != tc.in || b != tc.out || c != tc.keyless {
			t.Errorf("%s: shows in=%v out=%v keyless=%v", tc.name, a, b, c)
		}
		if tc.rv.All() != tc.all || tc.rv.Limited() != tc.limited || tc.rv.None() != tc.holdsNoBit {
			t.Errorf("%s: all=%v limited=%v none=%v", tc.name, tc.rv.All(), tc.rv.Limited(), tc.rv.None())
		}
	}
}

func listBodyFor(t *testing.T, h *TaskHandler, cid objproto.ConnectionID, one *protocol.TaskID) (protocol.ListResultBody, []byte) {
	t.Helper()
	conn := &fakeConn{id: cid, nextSendStreamID: 40}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List, RequestId: 5}}
	q := defaultListQuery()
	if one != nil {
		q.TaskId = *one
	}
	req.SetList(q)
	h.Handle(conn, encodeTaskControlRequest(t, req))
	if len(conn.sendStreams) == 0 {
		t.Fatal("no list body")
	}
	raw := conn.sendStreams[len(conn.sendStreams)-1].bytes
	return decodeListBody(t, raw), raw
}

// ls lists the named runner alone and says the list is limited by the grant,
// also when nothing was left out; nothing of the other one, nor of the
// server's machine, is in the body.
func TestListUnderARunnerSet(t *testing.T) {
	h := newTestHandler(t)
	in, out := inAndOut(h, "/repo")
	in.Link, in.LinkVia = protocol.RunnerLink_Via, out.Identity
	h.Registry.SetLink(in.ID, protocol.RunnerLink_Via, 0, "")
	h.Registry.mu.Lock()
	h.Registry.runners[in.ID].LinkVia = out.Identity
	h.Registry.mu.Unlock()
	h.ServerHostStats = &ServerHostStats{}
	h.ServerHostStats.Set(protocol.HostStats{}, testCPUUsage(5), time.Now())
	h.ServerRevision = "abc123"

	op, _ := listBodyFor(t, h, operatorConn(h, "9410").ConnectionID(), nil)
	if len(op.Runners) != 2 || op.RunnersLimited() || op.RunnersWithheld() || !op.ServerHostStatsPresent() || !op.ServerHostCpuUsagePresent() || !op.ServerBuildPresent() {
		t.Fatalf("operator: %d runners, limited=%v withheld=%v host=%v build=%v", len(op.Runners), op.RunnersLimited(), op.RunnersWithheld(), op.ServerHostStatsPresent(), op.ServerBuildPresent())
	}
	if i := slices.IndexFunc(op.Runners, func(r protocol.RunnerInfo) bool { return r.Id == in.Identity }); op.Runners[i].LinkVia != out.Identity {
		t.Fatal("control: the operator is not told the relay")
	}

	caller := limitedCaller(t, h, "ws:127.0.0.1:9411-1", 0, shownScope(t, 0, keyIn))
	b, raw := listBodyFor(t, h, caller, nil)
	if len(b.Runners) != 1 || b.Runners[0].Id != in.Identity || !b.RunnersLimited() || b.RunnersWithheld() {
		t.Fatalf("limited: %+v limited=%v withheld=%v", b.Runners, b.RunnersLimited(), b.RunnersWithheld())
	}
	if len(*b.RunnerBuildOrders()) != 1 || b.ServerHostStatsPresent() || b.ServerHostCpuUsagePresent() || b.ServerMaintenancePresent() || !b.ServerBuildPresent() {
		t.Errorf("orders=%d host=%v maint=%v build=%v", len(*b.RunnerBuildOrders()), b.ServerHostStatsPresent(), b.ServerMaintenancePresent(), b.ServerBuildPresent())
	}
	for what, leak := range map[string][]byte{"host name": []byte(out.Hostname), "runner id": out.Identity.Id[:], "connection id": []byte(out.ID.String()), "key": keyOut} {
		if bytes.Contains(raw, leak) {
			t.Errorf("the body holds the other runner's %s", what)
		}
	}

	h.Registry.Remove(out.ID)
	if b, _ := listBodyFor(t, h, caller, nil); len(b.Runners) != 1 || !b.RunnersLimited() {
		t.Errorf("the flag follows the fleet: %d runners limited=%v", len(b.Runners), b.RunnersLimited())
	}
	h.Registry.Remove(in.ID)
	if b, _ := listBodyFor(t, h, caller, nil); len(b.Runners) != 0 || !b.RunnersLimited() || b.RunnersWithheld() {
		t.Errorf("empty: limited=%v withheld=%v", b.RunnersLimited(), b.RunnersWithheld())
	}
}

// A shown machine's updater is another runner: named only when it is shown.
func TestListWithholdsAnUpdaterOutsideTheSet(t *testing.T) {
	f := newUpdateFixture(t)
	key, upKey := f.newKey(t, "lab"), f.newKey(t, "gmk")
	lab := f.add(t, "ws:127.0.0.1:9420-1", "lab", key, nil)
	up := f.addMaint(t, "ws:127.0.0.1:9421-1", "gmk", upKey, labOps)
	for _, both := range []bool{true, false} {
		keys := []ed25519.PublicKey{key}
		if both {
			keys = append(keys, upKey)
		}
		cid := limitedCaller(t, f.h, map[bool]string{true: "ws:127.0.0.1:9422-1", false: "ws:127.0.0.1:9422-2"}[both], 0, shownScope(t, 0, keys...))
		rows := f.h.runnersFor(pOf(f.h, cid).RunnerView())
		i := slices.IndexFunc(rows, func(r protocol.RunnerInfo) bool { return r.Id == lab.Identity })
		if i < 0 || !rows[i].MaintenancePresent() {
			t.Fatalf("both=%v: no maintenance row in %+v", both, rows)
		}
		m := rows[i].Maintenance()
		if len(m.Ops) == 0 {
			t.Errorf("both=%v: the machine's own operations are missing", both)
		}
		if m.UpdaterPresent() != both || (both && m.Updater().Id != up.Identity) {
			t.Errorf("both=%v: updater present=%v", both, m.UpdaterPresent())
		}
	}
}

func TestRunnerAndConnStreamsUnderARunnerSet(t *testing.T) {
	s := makeTestServer(t)
	in, out := keyedRunner("in", keyIn), keyedRunner("out", keyOut)
	var conns []streamingConn
	for i, e := range []*RunnerEntry{in, out} {
		e.ID = addActiveConn(s, "ws:127.0.0.1:9430-"+string(rune('1'+i)), time.Now())
		s.recordAuth(e.ID, e.Key)
		s.registry.Add(e)
		conns = append(conns, s.activeConns[e.ID])
	}
	cid := limitedCaller(t, s.taskHandler, "ws:127.0.0.1:9431-1", 0, shownScope(t, protocol.ScopeBase_Global, keyIn))
	check := func(when string) {
		t.Helper()
		if !s.connEventVisibleTo(cid, conns[0]) || s.connEventVisibleTo(cid, conns[1]) {
			t.Errorf("%s: conns.status in=%v out=%v", when, s.connEventVisibleTo(cid, conns[0]), s.connEventVisibleTo(cid, conns[1]))
		}
	}
	if !s.seesRunner(cid, keyIn) || s.seesRunner(cid, keyOut) {
		t.Error("runners.status does not follow the set")
	}
	check("connected")
	rows := s.ConnList(connViewOf(pOf(s.taskHandler, cid)))
	if len(rows) != 1 || rows[0].PrincipalRunner != in.Identity {
		t.Errorf("conns = %+v", rows)
	}
	// conn_closed is published after the registry forgot the runner: the key
	// its connection proved still decides.
	s.registry.Remove(in.ID)
	s.registry.Remove(out.ID)
	check("closing")
	if got := s.connInfoFor(conns[1], operatorConnView); got == nil || got.Role != protocol.ConnRole_Runner {
		t.Errorf("a closing runner's connection reads as %+v", got)
	}
}

func TestRunnerTrsfStateUnderARunnerSet(t *testing.T) {
	h := newTestHandler(t)
	in, out := inAndOut(h)
	cid := limitedCaller(t, h, "ws:127.0.0.1:9440-1", 0, shownScope(t, protocol.ScopeBase_Global, keyIn))
	ask := func(target objproto.ConnectionID) (bool, protocol.TrsfStateStatus) {
		asked := false
		h.RunnerTrsfStateFn = func(context.Context, protocol.ConnID) ([]protocol.TrsfConnState, int64, error) {
			asked = true
			return nil, 0, nil
		}
		conn := &fakeConn{id: cid, nextSendStreamID: 50}
		h.Handle(conn, trsfRequest(t, protocol.TrsfTarget_Runner, protocol.ConnIDFromObjproto(target)))
		resp := lastTaskControlResponse(t, conn)
		return asked, resp.TrsfState().Status
	}
	if asked, st := ask(in.ID); !asked || st != protocol.TrsfStateStatus_Ok {
		t.Errorf("the named runner: asked=%v %v", asked, st)
	}
	asked, st := ask(out.ID)
	unknownAsked, unknown := ask(tcid("nobody"))
	if asked || unknownAsked || st != unknown || st != protocol.TrsfStateStatus_RunnerOffline {
		t.Errorf("the other: asked=%v %v; an unknown one: %v", asked, st, unknown)
	}
}

// A runner answers telemetry as a client does, so `--client <a runner's cid>`
// must not read a runner that is not shown.
func TestClientTrsfStateDoesNotReachAHiddenRunner(t *testing.T) {
	s := makeTestServer(t)
	add := func(addr string, e *RunnerEntry) objproto.ConnectionID {
		cid := addActiveConn(s, addr, time.Now())
		if e != nil {
			e.ID = cid
			s.recordAuth(cid, e.Key)
			s.registry.Add(e)
		}
		return cid
	}
	in := add("ws:127.0.0.1:9460-1", keyedRunner("in", keyIn))
	out := add("ws:127.0.0.1:9460-2", keyedRunner("out", keyOut))
	client := add("ws:127.0.0.1:9460-3", nil)
	limited := connViewOf(pOf(s.taskHandler, limitedCaller(t, s.taskHandler, "ws:127.0.0.1:9461-1", 0, shownScope(t, protocol.ScopeBase_Global, keyIn))))
	// No peer answers here: a question that is put ends with the context, one
	// that is refused ends as an unknown connection.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, c := range []struct {
		name  string
		view  connView
		cid   objproto.ConnectionID
		asked bool
	}{
		{"named runner", limited, in, true},
		{"other runner", limited, out, false},
		{"client", limited, client, true},
		{"unknown", limited, tcid("nobody"), false},
		{"other runner, operator", operatorConnView, out, true},
	} {
		_, _, err := s.clientTrsfState(ctx, c.view, protocol.ConnIDFromObjproto(c.cid))
		if asked := err != nil && !errors.Is(err, errClientOffline); asked != c.asked {
			t.Errorf("%s: asked=%v (%v), want %v", c.name, asked, err, c.asked)
		}
	}
}

// runner log: a runner outside the set answers as an id nobody has, connected
// or gone, and never through a runner on its host.
func TestHostLogUnderARunnerSet(t *testing.T) {
	h := newTestHandler(t)
	in, out := inAndOut(h)
	p := pOf(h, limitedCaller(t, h, "ws:127.0.0.1:9450-1", protocol.Capability_HostLog, shownScope(t, 0, keyIn)))
	if _, ans := h.runnerForHostLog(p, in.Identity); ans != ReadOwn {
		t.Errorf("the named runner: %v", ans)
	}
	unknownE, unknown := h.runnerForHostLog(p, testRunnerID("nobody"))
	if e, ans := h.runnerForHostLog(p, out.Identity); ans != unknown || ans != ReadOffline || e.Hostname != unknownE.Hostname {
		t.Errorf("the other: %v %q, an unknown one: %v", ans, e.Hostname, unknown)
	}
	// Restarted under new identities, two slots each: ambiguous is told of
	// the named host only.
	for _, old := range []*RunnerEntry{in, out} {
		h.Registry.Remove(old.ID)
		for _, n := range []string{"x", "y"} {
			e := keyedRunner(old.Hostname+n, old.Key)
			e.Hostname = old.Hostname
			h.Registry.Add(e)
		}
	}
	if _, ans := h.runnerForHostLog(p, in.Identity); ans != ReadAmbiguous {
		t.Errorf("the named host, two runners: %v", ans)
	}
	if _, ans := h.runnerForHostLog(p, out.Identity); ans != ReadOffline {
		t.Errorf("the other host, two runners: %v", ans)
	}
}

// An ambiguous open: candidates only when every one is shown; else told that
// some are not, naming none, and not offered the rest as if they were all.
// What may be opened is unchanged: a pin to the runner outside still opens.
func TestAmbiguousOpenUnderARunnerSet(t *testing.T) {
	h := newTestHandler(t)
	in, out := keyedRunner("in", keyIn, "/r"), keyedRunner("out", keyOut, "/r")
	in.Conn, out.Conn = newOpenableConn(t), newOpenableConn(t)
	in.MaxTasks, out.MaxTasks = 4, 4
	h.Registry.Add(in)
	h.Registry.Add(out)
	open := func(cid objproto.ConnectionID, sel protocol.RunnerSelector, agent string) (protocol.OpenInteractiveResponse, *protocol.RunnerCandidatesBody) {
		r := protocol.OpenInteractiveRequest{Kind: protocol.TaskKind_Interactive, Selector: sel}
		r.SetRepoPath([]byte("/r"))
		r.SetDetached(true)
		r.SetAgentProfile([]byte(agent))
		p := pOf(h, cid)
		return h.handleOpenInteractive(p, p.Held(), &fakeConn{id: cid, nextSendStreamID: 10}, &r, protocol.CallerOf(protocol.CallerKind_Agent), "")
	}
	both := limitedCaller(t, h, "ws:127.0.0.1:9460-1", protocol.Capability_Spawn, shownScope(t, 0, keyIn, keyOut))
	if resp, body := open(both, protocol.RunnerSelector{}, ""); resp.Status != protocol.OpenInteractiveStatus_AmbiguousRunner || body == nil || len(body.Candidates) != 2 {
		t.Fatalf("every candidate shown: %v %+v", resp.Status, body)
	}
	one := limitedCaller(t, h, "ws:127.0.0.1:9460-2", protocol.Capability_Spawn, shownScope(t, 0, keyIn))
	resp, body := open(one, protocol.RunnerSelector{}, "")
	msg := string(resp.ErrorMsg)
	if resp.Status != protocol.OpenInteractiveStatus_RunnerChoiceHidden || body != nil || !strings.Contains(msg, "outside the runners your runner_view shows") {
		t.Fatalf("one hidden: %v %v %q", resp.Status, body, msg)
	}
	for _, leak := range []string{"host-", "/r", out.ID.String(), out.Identity.Hex()} {
		if strings.Contains(msg, leak) {
			t.Errorf("message holds %q: %s", leak, msg)
		}
	}
	for _, host := range []string{"host-in", "host-out"} {
		if resp, _ := open(one, hostSel(t, host), ""); resp.Status != protocol.OpenInteractiveStatus_Ok {
			t.Errorf("--host %s: %v %q", host, resp.Status, resp.ErrorMsg)
		}
	}
}

func TestLacksRootRefusalUnderARunnerSet(t *testing.T) {
	h := newTestHandler(t)
	h.Registry.Add(keyedRunner("in", keyIn, "/in/root"))
	h.Registry.Add(keyedRunner("out", keyOut, "/out/root"))
	p := pOf(h, limitedCaller(t, h, "ws:127.0.0.1:9470-1", 0, shownScope(t, 0, keyIn)))
	if msg, _ := h.lacksRootRefusal(p, hostSel(t, "host-in"), "/x", placedTask{}); !strings.Contains(msg, "/in/root") {
		t.Errorf("the named runner: %q", msg)
	}
	msg, ok := h.lacksRootRefusal(p, hostSel(t, "host-out"), "/x", placedTask{})
	if !ok || strings.Contains(msg, "root)") || strings.Contains(msg, "/out") || strings.Contains(msg, "roots") {
		t.Errorf("the other: %q", msg)
	}
}

func TestWaitReasonUnderARunnerSet(t *testing.T) {
	h := newTestHandler(t)
	in, out := keyedRunner("in", keyIn, "/in", "/both"), keyedRunner("out", keyOut, "/out", "/both")
	for _, e := range []*RunnerEntry{in, out} {
		e.ActiveTasks["x"] = struct{}{}
		h.Registry.Add(e)
	}
	rv := pOf(h, limitedCaller(t, h, "ws:127.0.0.1:9480-1", 0, shownScope(t, 0, keyIn))).RunnerView()
	all := operatorRunnerView(h)
	any := protocol.RunnerSelector{}
	for _, tc := range []struct {
		repo        string
		sel         protocol.RunnerSelector
		op, limited protocol.WaitReason
	}{
		{"/in", any, protocol.WaitReason_AllBusy, protocol.WaitReason_AllBusy},
		{"/out", any, protocol.WaitReason_AllBusy, protocol.WaitReason_None},
		{"/both", any, protocol.WaitReason_AllBusy, protocol.WaitReason_None},
		{"/x", any, protocol.WaitReason_NoCandidate, protocol.WaitReason_NoCandidate},
		{"/x", hostSel(t, "host-in"), protocol.WaitReason_LacksRoot, protocol.WaitReason_LacksRoot},
		{"/x", hostSel(t, "host-out"), protocol.WaitReason_LacksRoot, protocol.WaitReason_None},
	} {
		e := TaskEntry{ID: strings.Repeat("d", 32), RepoPath: tc.repo, Selector: tc.sel, Status: protocol.TaskStatus_Queued, RunMode: protocol.RunMode_Background, Kind: protocol.TaskKind_Oneshot}
		if got := h.waitReasonFor(all, e); got != tc.op {
			t.Errorf("operator %s %v: %v, want %v", tc.repo, tc.sel.Kind, got, tc.op)
		}
		if got := h.waitReasonFor(rv, e); got != tc.limited {
			t.Errorf("limited %s %v: %v, want %v", tc.repo, tc.sel.Kind, got, tc.limited)
		}
	}
}

// The runners asked in another's place: each by itself, a gone one by the key
// it registered with, one the registry never saw withheld.
func TestAskedRunnersUnderARunnerSet(t *testing.T) {
	h := newTestHandler(t)
	in, out := inAndOut(h)
	h.Registry.Remove(in.ID)
	cid := limitedCaller(t, h, "ws:127.0.0.1:9490-1", 0, shownScope(t, 0, keyIn))
	never := testRunnerID("never")
	ask := func(rv gate.RunnerView) []protocol.RunnerID {
		a := protocol.ReadRunnerAnswer{}
		a.SetAsked([]protocol.RunnerID{in.Identity, out.Identity, never})
		h.withholdAsked(rv, &a)
		return a.Asked
	}
	if got := ask(operatorRunnerView(h)); !slices.Equal(got, []protocol.RunnerID{in.Identity, out.Identity, never}) {
		t.Errorf("operator: %v", got)
	}
	if got := ask(pOf(h, cid).RunnerView()); !slices.Equal(got, []protocol.RunnerID{in.Identity, {}, {}}) {
		t.Errorf("limited: %v", got)
	}
}

// runner maint names its updaters to who sees them; the names a roots file
// could not resolve only to who sees every runner.
func TestMaintUpdaterUnderARunnerSet(t *testing.T) {
	f := newUpdateFixture(t)
	key, upKey := f.newKey(t, "lab"), f.newKey(t, "gmk")
	lab := f.add(t, "ws:127.0.0.1:9500-1", "lab", key, nil)
	f.addMaint(t, "ws:127.0.0.1:9501-1", "gmk", upKey, labOps)
	for _, tc := range []struct {
		name  string
		shown ed25519.PublicKey
		want  int
	}{{"the updater shown", upKey, 1}, {"another shown", key, 0}} {
		scope := runnerOpsScope(t, protocol.ScopeBase_None, opsOn{key, []string{"*"}})
		scope.Overrides = append(scope.Overrides, shownScope(t, 0, tc.shown).Overrides...)
		conn := maintainer(t, f.h, maintBit|protocol.Capability_RunnerView, scope)
		if _, body := f.maintAs(t, conn, lab.Identity.Hex(), "", false); body == nil || len(body.Updaters) != tc.want {
			t.Errorf("%s: %+v", tc.name, body)
		}
	}
}

// A runner_set's labels resolve among the runners the granter sees; one
// outside answers as one nobody enrolled.
func TestRunnerSetNamesResolveInsideTheView(t *testing.T) {
	f := newUpdateFixture(t)
	lab := f.newKey(t, "lab")
	f.newKey(t, "gate-2")
	const kind = protocol.ConditionKind_RunnerSet
	namer := func(cid objproto.ConnectionID) authority.RunnerNamer { return f.h.runnerNamer(pOf(f.h, cid)) }
	full := namer(limitedCaller(t, f.h, "ws:127.0.0.1:9510-1", 0, authority.Scope{}))
	for _, text := range []string{"lab", hex.EncodeToString(lab)[:12]} {
		if got, err := full(kind, text); err != nil || !bytes.Equal(got, lab) {
			t.Errorf("%q = %x, %v", text, got, err)
		}
	}
	only := namer(limitedCaller(t, f.h, "ws:127.0.0.1:9510-2", 0, shownScope(t, 0, lab)))
	if got, err := only(kind, "lab"); err != nil || !bytes.Equal(got, lab) {
		t.Errorf("its own runner: %x, %v", got, err)
	}
	_, there := only(kind, "gate-2")
	_, not := only(kind, "gate-3")
	if there == nil || not == nil || strings.Replace(there.Error(), "gate-2", "gate-3", 1) != not.Error() {
		t.Errorf("a label outside answers apart from an unknown one: %v / %v", there, not)
	}
	// runner_view names no runner_maint target, and the reverse.
	if _, err := full(protocol.ConditionKind_RunnerOpSet, "lab"); err == nil {
		t.Error("runner_view alone resolved a runner_op_set label")
	}
	maint := namer(maintainer(t, f.h, maintBit, authority.Scope{Base: protocol.ScopeBase_Global}).ConnectionID())
	if _, err := maint(kind, "lab"); err == nil {
		t.Error("runner_maint alone resolved a runner_set label")
	}
}

func TestRunnerSetSurvivesTheWAL(t *testing.T) {
	c := shownScope(t, 0, keyIn, keyOut).Overrides[0].Cond
	w := conditionToWAL(c)
	if back := conditionFromWAL(w); back == nil || back.Kind != protocol.ConditionKind_RunnerSet || back.Spec() != c.Spec() {
		t.Fatalf("back = %v, want %s", back, c.Spec())
	}
	if back := conditionFromWAL(conditionToWAL(shownScope(t, 0).Overrides[0].Cond)); back == nil || back.AdmitsRunner(authority.RunnerKeyName(keyIn)) {
		t.Errorf("a set naming none came back as %v", back)
	}
	w.RunnerSet[0] = "lab"
	if back := conditionFromWAL(w); back == nil || back.Kind != 0 {
		t.Errorf("a label in the log was read as %v", back)
	}
	// A kind this build does not know, as kind 6 is to an older one.
	if back := conditionFromWAL(&WALCondition{Kind: 250}); back == nil || back.AdmitsRunner(authority.RunnerKeyName(keyIn)) {
		t.Errorf("an unknown kind shows a runner: %v", back)
	}
}

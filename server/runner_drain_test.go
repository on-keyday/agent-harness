package server

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// runner drain: a drained runner is given no new task on any path that places
// one, what it runs goes on, and the mark is the runner process's.

// addDrainable registers a one-root runner whose id, identity and hostname
// come from name.
func addDrainable(t *testing.T, h *TaskHandler, name, root string, profiles ...string) RunnerEntry {
	t.Helper()
	now := time.Now()
	if _, err := h.Registry.Add(&RunnerEntry{ID: tcid(name), Identity: testRunnerID(name), Hostname: "host-" + name, AllowedRoots: []string{root},
		AgentProfiles: profiles, OneshotSessions: true, MaxTasks: 2, ActiveTasks: map[string]struct{}{},
		ConnectedAt: now, LastTaskActivity: now, Conn: &fakeConn{}}); err != nil {
		t.Fatal(err)
	}
	e, _ := h.Registry.Get(tcid(name))
	return e
}

func setDrain(t *testing.T, r *Registry, name string, on bool) {
	t.Helper()
	if _, _, ok := r.SetDraining(testRunnerID(name), on); !ok {
		t.Fatalf("runner %s is not connected", name)
	}
}

func drainFG(h *TaskHandler, sel protocol.RunnerSelector, agent string) protocol.OpenInteractiveResponse {
	req := &protocol.OpenInteractiveRequest{Kind: protocol.TaskKind_Interactive, Selector: sel}
	req.SetRepoPath([]byte("/r"))
	req.SetAgentProfile([]byte(agent))
	p := pOf(h, objproto.ConnectionID{})
	resp, _ := h.handleOpenInteractive(p, p.Held(), nil, req, protocol.OperatorOn(protocol.ClientSurface_Cli), "")
	return resp
}

func drainBG(h *TaskHandler, sel protocol.RunnerSelector, agent string) protocol.OpenInteractiveResponse {
	oi := bgOpen(agent)
	oi.Selector = sel
	return openBG(h, oi, "p")
}

var anyRunner protocol.RunnerSelector

func TestDrainedRunnerRefusesForegroundOpens(t *testing.T) {
	h := newTestHandler(t)
	addDrainable(t, h, "A", "/r", "claude", "codex")
	// The fake connection opens no stream, so an accepted open ends in some
	// other status: what a control shows is that it is not runner_draining.
	draining := func(r protocol.OpenInteractiveResponse) bool {
		return r.Status == protocol.OpenInteractiveStatus_RunnerDraining
	}
	if r := drainFG(h, hostSel(t, "host-A"), "claude"); draining(r) {
		t.Fatalf("control: %q", r.ErrorMsg)
	}
	setDrain(t, h.Registry, "A", true)
	for name, r := range map[string]protocol.OpenInteractiveResponse{
		"pinned":              drainFG(h, hostSel(t, "host-A"), "claude"),
		"unpinned":            drainFG(h, anyRunner, "claude"),
		"no agent named":      drainFG(h, anyRunner, ""),
		"agent nobody offers": drainFG(h, anyRunner, "pi"),
	} {
		if !draining(r) || !strings.Contains(string(r.ErrorMsg), "host-A") || !strings.Contains(string(r.ErrorMsg), "--off") {
			t.Errorf("%s: %v %q", name, r.Status, r.ErrorMsg)
		}
	}
	// Another runner takes what names none, not what names the drained one.
	addDrainable(t, h, "B", "/r", "claude")
	if r := drainFG(h, anyRunner, "claude"); draining(r) {
		t.Errorf("another runner is free: %q", r.ErrorMsg)
	}
	if r := drainFG(h, hostSel(t, "host-A"), "claude"); !draining(r) {
		t.Errorf("pinned beside another: %v", r.Status)
	}
	// codex is on the drained one only.
	if r := drainFG(h, anyRunner, "codex"); !draining(r) {
		t.Errorf("agent only the drained one offers: %v %q", r.Status, r.ErrorMsg)
	}
	// An agent neither offers is what it was without a drain.
	if r := drainFG(h, anyRunner, "pi"); r.Status != protocol.OpenInteractiveStatus_ProfileUnavailable {
		t.Errorf("agent nobody offers: %v", r.Status)
	}
	// A host nobody has stays pinned_not_found.
	if r := drainFG(h, hostSel(t, "nowhere"), "claude"); r.Status != protocol.OpenInteractiveStatus_PinnedNotFound {
		t.Errorf("absent host: %v", r.Status)
	}
	setDrain(t, h.Registry, "A", false)
	if r := drainFG(h, hostSel(t, "host-A"), "claude"); draining(r) {
		t.Errorf("after --off: %q", r.ErrorMsg)
	}
}

func TestDrainedRunnerRefusesAResume(t *testing.T) {
	h := newTestHandler(t)
	addDrainable(t, h, "A", "/r", "claude", "codex")
	setDrain(t, h.Registry, "A", true)
	id := endedBG(t, h, protocol.TaskKind_Interactive)
	fg := resumeReq(id, &protocol.OpenInteractiveRequest{Kind: protocol.TaskKind_Interactive, Selector: hostSel(t, "host-A")})
	fg.SetRunModeSet(true)
	p := pOf(h, objproto.ConnectionID{})
	if r, _ := h.handleOpenInteractive(p, p.Held(), nil, fg, protocol.OperatorOn(protocol.ClientSurface_Cli), ""); r.Status != protocol.OpenInteractiveStatus_RunnerDraining {
		t.Fatalf("foreground: %v %q", r.Status, r.ErrorMsg)
	}
	bg := resumeReq(id, bgOpen("claude"))
	bg.Selector = hostSel(t, "host-A")
	if r := openBG(h, bg, "again"); r.Status != protocol.OpenInteractiveStatus_RunnerDraining {
		t.Fatalf("background: %v %q", r.Status, r.ErrorMsg)
	}
	if e, _ := h.Tasks.Get(id); e.Run != 1 || e.Status != protocol.TaskStatus_Cancelled {
		t.Fatalf("a refused resume changed the task: %+v", e)
	}
	setDrain(t, h.Registry, "A", false)
	if r := openBG(h, bg, "again"); r.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("control: %v %q", r.Status, r.ErrorMsg)
	}
}

// A background open that names the runner is refused; one that names none
// waits and says why, as a task already queued does, and --off places both.
func TestDrainedRunnerAndBackgroundOpens(t *testing.T) {
	h := newTestHandler(t)
	addDrainable(t, h, "A", "/r", "claude", "codex")
	before := drainBG(h, hostSel(t, "host-A"), "claude") // queued before the drain, and pinned
	setDrain(t, h.Registry, "A", true)
	n := len(h.Tasks.List(0))
	if r := drainBG(h, hostSel(t, "host-A"), "claude"); r.Status != protocol.OpenInteractiveStatus_RunnerDraining {
		t.Fatalf("pinned: %v %q", r.Status, r.ErrorMsg)
	}
	if len(h.Tasks.List(0)) != n {
		t.Fatal("a refused open left a task")
	}
	free := drainBG(h, anyRunner, "codex")
	if free.Status != protocol.OpenInteractiveStatus_Ok || !free.Queued() {
		t.Fatalf("unpinned: %v %q", free.Status, free.ErrorMsg)
	}
	ids := []string{hex.EncodeToString(before.TaskId.Id[:]), hex.EncodeToString(free.TaskId.Id[:])}
	var started []string
	s := NewScheduler(h.Registry, h.Tasks, func(_ objproto.ConnectionID, id string) error { started = append(started, id); return nil })
	s.Tick()
	if len(started) != 0 {
		t.Fatalf("placed on a drained runner: %v", started)
	}
	for _, id := range ids {
		if w := waitReasonOf(t, h, id); w != protocol.WaitReason_RunnerDraining {
			t.Errorf("wait %v", w)
		}
		e, _ := h.Tasks.Get(id)
		if w := h.waitReasonFor(taskView(t, h), e); w != protocol.WaitReason_None {
			t.Errorf("told to a caller shown no runner: %v", w)
		}
	}
	// With another runner that is full, that one is what the unpinned waits for.
	addDrainable(t, h, "B", "/r", "codex")
	h.Registry.BindTask(tcid("B"), "x1")
	h.Registry.BindTask(tcid("B"), "x2")
	if w := waitReasonOf(t, h, ids[1]); w != protocol.WaitReason_AllBusy {
		t.Errorf("another runner is full: %v", w)
	}
	setDrain(t, h.Registry, "A", false)
	s.Tick()
	if len(started) != 2 {
		t.Fatalf("after --off started %v, want both", started)
	}
}

// A caller not shown the runner is refused with the same status and without
// its name or identity.
func TestDrainRefusalHidesTheRunner(t *testing.T) {
	h := newTestHandler(t)
	e := addDrainable(t, h, "A", "/r", "claude")
	setDrain(t, h.Registry, "A", true)
	msg, ok := h.drainRefusal(taskView(t, h), "/r", anyRunner, placedTask{}, "claude", false)
	if !ok || strings.Contains(msg, "host-A") || strings.Contains(msg, e.Identity.Hex()[:8]) {
		t.Fatalf("%v %q", ok, msg)
	}
	if msg, _ := h.drainRefusal(operatorRunnerView(h), "/r", anyRunner, placedTask{}, "claude", false); !strings.Contains(msg, "host-A") {
		t.Fatalf("control: %q", msg)
	}
}

// The refusal is one datagram however many runners are drained.
func TestDrainRefusalIsBounded(t *testing.T) {
	h := newTestHandler(t)
	for i := range 40 {
		name := fmt.Sprintf("%s-%02d", strings.Repeat("n", 60), i)
		now := time.Now()
		id := buildTestCID(fmt.Sprintf("ws:127.0.0.1:%d-1", 9100+i))
		h.Registry.Add(&RunnerEntry{ID: id, Identity: runnerIDOf(fmt.Sprintf("%02d", i)), Hostname: name, AllowedRoots: []string{"/r"}, MaxTasks: 1,
			ActiveTasks: map[string]struct{}{}, ConnectedAt: now, LastTaskActivity: now, Conn: &fakeConn{}})
		h.Registry.SetDraining(runnerIDOf(fmt.Sprintf("%02d", i)), true)
	}
	msg, ok := h.drainRefusal(operatorRunnerView(h), "/r", anyRunner, placedTask{}, "", false)
	if !ok || len(msg) > 700 || !strings.Contains(msg, "35 more") {
		t.Fatalf("%v %d bytes %q", ok, len(msg), msg)
	}
	// By bytes too: a hostname is free text.
	h = newTestHandler(t)
	for i := range 5 {
		addDrainable(t, h, fmt.Sprintf("%c", 'A'+i), "/r")
		e, _ := h.Registry.Get(tcid(fmt.Sprintf("%c", 'A'+i)))
		h.Registry.Remove(e.ID)
		e.Hostname = strings.Repeat("é", 120)
		h.Registry.Add(&e)
		h.Registry.SetDraining(e.Identity, true)
	}
	msg, ok = h.drainRefusal(operatorRunnerView(h), "/r", anyRunner, placedTask{}, "", false)
	if !ok || len(msg) > 700 || !utf8.ValidString(msg) || !strings.Contains(msg, "--off") {
		t.Fatalf("%v %d bytes %q", ok, len(msg), msg)
	}
}

// The mark is the process's: a reconnect (same identity) keeps it, a restart
// (new identity) does not have it.
func TestDrainSurvivesAReconnectAndEndsAtARestart(t *testing.T) {
	r := NewRegistry()
	add := func(cid, identity string) RunnerEntry {
		id := buildTestCID(cid)
		if _, err := r.Add(&RunnerEntry{ID: id, Identity: runnerIDOf(identity), Hostname: "h", AllowedRoots: []string{"/r"}, MaxTasks: 1,
			ActiveTasks: map[string]struct{}{}, ConnectedAt: time.Now(), Conn: &fakeConn{}}); err != nil {
			t.Fatal(err)
		}
		e, _ := r.Get(id)
		return e
	}
	first := add("ws:127.0.0.1:9701-1", "p1")
	if e, changed, ok := r.SetDraining(first.Identity, true); !ok || !changed || e.Status() != protocol.RunnerStatus_Draining {
		t.Fatalf("drain: %v %v %v", e.Status(), changed, ok)
	}
	if _, changed, _ := r.SetDraining(first.Identity, true); changed {
		t.Fatal("a second drain reports a change")
	}
	// While the old connection is still there, and after it is gone.
	if e := add("ws:127.0.0.1:9702-1", "p1"); !e.Draining {
		t.Fatal("a takeover lost the mark")
	}
	r.Remove(buildTestCID("ws:127.0.0.1:9701-1"))
	r.Remove(buildTestCID("ws:127.0.0.1:9702-1"))
	if _, _, ok := r.SetDraining(first.Identity, false); ok {
		t.Fatal("a runner that is not connected was undrained")
	}
	if e := add("ws:127.0.0.1:9703-1", "p1"); !e.Draining || len(r.Candidates("/r", anyRunner, placedTask{})) != 0 {
		t.Fatal("a reconnect lost the mark")
	}
	r.Remove(buildTestCID("ws:127.0.0.1:9703-1"))
	if e := add("ws:127.0.0.1:9704-1", "p2"); e.Draining || len(r.Candidates("/r", anyRunner, placedTask{})) != 1 {
		t.Fatal("a restarted runner is still drained")
	}
	if _, _, ok := r.SetDraining(protocol.RunnerID{}, true); ok {
		t.Fatal("the zero identity was drained")
	}
}

// A runner chosen before the drain does not get the task after it; a held task
// it still runs is adopted.
func TestDrainAndBinding(t *testing.T) {
	h := newTestHandler(t)
	addDrainable(t, h, "A", "/r", "claude")
	if !h.Registry.BindTask(tcid("A"), "t0") {
		t.Fatal("control")
	}
	setDrain(t, h.Registry, "A", true)
	if h.Registry.BindTask(tcid("A"), "t1") {
		t.Fatal("a drained runner took a new task")
	}
	if !h.Registry.BindHeldTask(tcid("A"), "t2") {
		t.Fatal("a drained runner's own held task was not adopted")
	}
	e, _ := h.Registry.Get(tcid("A"))
	if len(e.ActiveTasks) != 2 {
		t.Fatalf("active %v", e.ActiveTasks)
	}
}

// Reading an ended task's records gives the runner no task.
func TestDrainedRunnerIsStillRead(t *testing.T) {
	h := newTestHandler(t)
	addDrainable(t, h, "A", "/r", "claude")
	task := TaskEntry{ID: strings.Repeat("ab", 16), RepoPath: "/r", AgentProfile: "claude"}
	want := len(h.Registry.ReadCandidates(task))
	setDrain(t, h.Registry, "A", true)
	if got := len(h.Registry.ReadCandidates(task)); want != 1 || got != want {
		t.Fatalf("read candidates %d, %d before", got, want)
	}
}

func TestDrainAndIssueDecide(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	addDrainable(t, s.taskHandler, "A", "/repo", "claude")
	setDrain(t, s.registry, "A", true)
	id := putIssue(t, s, Issue{})
	in := decideInput(t, s, -1, "go")
	in.Selector = hostSel(t, "host-A")
	if hexID, st, msg := s.decideIssue(id, in); st != protocol.IssueStatus_RunnerDraining || hexID != "" || !strings.Contains(msg, "host-A") {
		t.Fatalf("pinned: %q %v %q", hexID, st, msg)
	}
	if i := getIssue(t, s, id); i.State != protocol.IssueState_Open || len(s.tasks.List(0)) != 0 {
		t.Fatalf("refused decide left %v, %d tasks", i.State, len(s.tasks.List(0)))
	}
	task := terminalTask(t, s)
	res := resumeDecideInput(t, s, task, "again")
	res.Selector = hostSel(t, "host-A")
	if _, st, _ := s.decideIssue(id, res); st != protocol.IssueStatus_RunnerDraining {
		t.Fatalf("pinned resume: %v", st)
	}
	// The control names no runner: it queues.
	hexID, st, msg := s.decideIssue(id, decideInput(t, s, -1, "go"))
	if st != protocol.IssueStatus_Ok {
		t.Fatalf("unpinned: %v %q", st, msg)
	}
	if w := waitReasonOf(t, s.taskHandler, hexID); w != protocol.WaitReason_RunnerDraining {
		t.Fatalf("wait %v", w)
	}
}

func TestDrainAndScheduleCreate(t *testing.T) {
	e := newSchedEnv(t)
	e.addCandidate("claude")
	setDrain(t, e.h.Registry, "R", true)
	op := operatorConn(e.h, "9711").ConnectionID()
	if r := e.create(t, op, createSpec(), "go"); r.Status != protocol.ScheduleStatus_RunnerDraining || !strings.Contains(string(r.Message), "draining") {
		t.Fatalf("%v %q", r.Status, r.Message)
	}
	if len(e.store.List()) != 0 {
		t.Fatal("a refused create left a schedule")
	}
	setDrain(t, e.h.Registry, "R", false)
	if r := e.create(t, op, createSpec(), "go"); r.Status != protocol.ScheduleStatus_Ok {
		t.Fatalf("control: %v %q", r.Status, r.Message)
	}
}

func TestDrainAndScheduleFiring(t *testing.T) {
	for _, c := range []struct {
		name   string
		pinned bool
		state  protocol.ScheduleTaskState
		want   protocol.ScheduleOutcome
	}{
		{"pinned resume", true, protocol.ScheduleTaskState_Bound, protocol.ScheduleOutcome_SkippedRefused},
		{"pinned create", true, protocol.ScheduleTaskState_PendingCreate, protocol.ScheduleOutcome_SkippedRefused},
		{"unpinned", false, protocol.ScheduleTaskState_Bound, protocol.ScheduleOutcome_Fired},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := newFireServer(t, t.TempDir())
			addDrainable(t, s.taskHandler, "A", "/repo", "claude")
			setDrain(t, s.registry, "A", true)
			task := ""
			if c.state == protocol.ScheduleTaskState_Bound {
				task = terminalTask(t, s)
			}
			sc := fireTestSchedule(1, c.state, task)
			if c.pinned {
				sc.Selector = hostSel(t, "host-A")
			}
			putSchedule(t, s, sc)
			before := len(s.tasks.List(0))
			if got := s.fireSchedule(sc.ID, sc.NextAt, false); got != c.want {
				t.Fatalf("outcome %v, want %v", got, c.want)
			}
			e := getSched(t, s, sc.ID).History[0]
			if c.pinned && (!strings.Contains(e.Message, "runner_draining") || len(s.tasks.List(0)) != before) {
				t.Fatalf("history %q, %d tasks (%d before)", e.Message, len(s.tasks.List(0)), before)
			}
			if !c.pinned {
				if w := waitReasonOf(t, s.taskHandler, task); w != protocol.WaitReason_RunnerDraining {
					t.Fatalf("wait %v", w)
				}
			}
		})
	}
}

// --- the verb ---

func drainVerb(t *testing.T, h *TaskHandler, conn *fakeConn, prefix string, off bool) protocol.TaskControlResponse {
	t.Helper()
	r := protocol.RunnerDrainRequest{}
	r.SetPrefix([]byte(prefix))
	r.SetOff(off)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerDrain, RequestId: 7}}
	req.SetRunnerDrain(r)
	h.Handle(conn, encodeTaskControlRequest(t, req))
	return lastTaskControlResponse(t, conn)
}

func TestRunnerDrainVerb(t *testing.T) {
	f := newKickFixture(t)
	var updated []RunnerEntry
	ticks := make(chan struct{}, 4)
	f.h.OnRunnerUpdated = func(e RunnerEntry) { updated = append(updated, e) }
	f.h.OnChange = func() { ticks <- struct{}{} }
	op := keyVerbConn(f.h)
	status := func(prefix string, off bool) protocol.RunnerDrainResponse {
		t.Helper()
		r := drainVerb(t, f.h, op, prefix, off)
		if r.RunnerDrain() == nil {
			t.Fatalf("answered %v", r.Kind)
		}
		return *r.RunnerDrain()
	}
	f.addRunner(t, "ws:127.0.0.1:9720-1", "twin-a")
	f.addRunner(t, "ws:127.0.0.1:9721-1", "twin-b")
	busy := f.addRunner(t, "ws:127.0.0.1:9722-1", "busy", "00112233445566778899aabbccddeeff", "ff112233445566778899aabbccddeeff")
	for prefix, want := range map[string]protocol.RunnerDrainStatus{
		"ffffffff":                protocol.RunnerDrainStatus_NotFound,
		busy.Identity.Hex()[:7]:   protocol.RunnerDrainStatus_NotFound,
		busy.Identity.Hex() + "0": protocol.RunnerDrainStatus_NotFound,
		identityHex("twin-a")[:8]: protocol.RunnerDrainStatus_AmbiguousPrefix,
	} {
		if r := status(prefix, false); r.Status != want {
			t.Errorf("%s: %v, want %v", prefix, r.Status, want)
		}
	}
	if len(updated) != 0 {
		t.Fatal("a refused drain changed a runner")
	}
	r := status(strings.ToUpper(busy.Identity.Hex()), false)
	if r.Status != protocol.RunnerDrainStatus_Ok || !r.Changed() || r.ActiveTasks != 2 || r.Runner.Id != busy.Identity || string(r.Runner.Hostname) != "h-busy" {
		t.Fatalf("drain: %+v", r)
	}
	if len(updated) != 1 || updated[0].Status() != protocol.RunnerStatus_Draining {
		t.Fatalf("clients were told %+v", updated)
	}
	if _, sent := leaveSentTo(busy.Conn); sent {
		t.Fatal("a drain made the runner leave")
	}
	if r := status(busy.Identity.Hex(), false); r.Changed() || len(updated) != 1 {
		t.Fatalf("a repeat: %+v", r)
	}
	if len(ticks) != 0 {
		t.Fatal("a drain ran the scheduler")
	}
	if r := status(busy.Identity.Hex(), true); !r.Changed() || r.ActiveTasks != 2 {
		t.Fatalf("--off: %+v", r)
	}
	select {
	case <-ticks:
	case <-time.After(5 * time.Second):
		t.Fatal("--off did not run the scheduler")
	}
	if e, _ := f.n.reg.Get(busy.ID); e.Draining {
		t.Fatal("still drained")
	}
}

// The bit and the reach are runner kick's.
func TestRunnerDrainReach(t *testing.T) {
	f := newKickFixture(t)
	e := f.addRunner(t, "ws:127.0.0.1:9730-1", "victim") // on an unbound key
	drained := func() bool { g, _ := f.n.reg.Get(e.ID); return g.Draining }

	other := keyVerbConn(f.h)
	id := f.h.Tasks.Create("r", "p", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil,
		authority.Grant{Caps: protocol.Capability_RunnerAdmin | protocol.Capability_RunnerMaint | protocol.Capability_RunnerView, Scope: authority.Scope{Base: protocol.ScopeBase_Global}}, "")
	recordTask(t, f.h, other.ConnectionID(), id)
	if r := drainVerb(t, f.h, other, e.Identity.Hex(), false); r.Kind != protocol.TaskControlKind_PermissionDenied || drained() {
		t.Fatalf("without runner_enroll: %v drained=%v", r.Kind, drained())
	}
	narrow := scopedEnroller(t, f.h, authority.Scope{Base: protocol.ScopeBase_Subtree})
	if resp := drainVerb(t, f.h, narrow, e.Identity.Hex(), false); resp.RunnerDrain() == nil || resp.RunnerDrain().Status != protocol.RunnerDrainStatus_NotFound || drained() {
		t.Fatalf("out of reach: %+v drained=%v", resp.RunnerDrain(), drained())
	}
	wide := scopedEnroller(t, f.h, authority.Scope{Base: protocol.ScopeBase_Global})
	if resp := drainVerb(t, f.h, wide, e.Identity.Hex(), false); resp.RunnerDrain() == nil || resp.RunnerDrain().Status != protocol.RunnerDrainStatus_Ok || !drained() {
		t.Fatalf("control: %+v drained=%v", resp.RunnerDrain(), drained())
	}
	if resp := drainVerb(t, f.h, narrow, e.Identity.Hex(), true); resp.RunnerDrain() == nil || resp.RunnerDrain().Status != protocol.RunnerDrainStatus_NotFound || !drained() {
		t.Fatalf("--off out of reach: %+v drained=%v", resp.RunnerDrain(), drained())
	}
}

// Clients are told a drained process's reconnect as what it is, not as Idle.
func TestDrainedReconnectEvent(t *testing.T) {
	s := New(Config{})
	events := captureRunnerEvents(s)
	addDrainable(t, s.taskHandler, "A", "/r")
	setDrain(t, s.registry, "A", true)
	s.registry.Remove(tcid("A"))
	addDrainable(t, s.taskHandler, "A", "/r")
	evs := events()
	if len(evs) != 3 || evs[0].RunnerStatus != protocol.RunnerStatus_Idle || evs[2].RunnerStatus != protocol.RunnerStatus_Draining {
		t.Fatalf("events %+v, want registered idle, offline, registered draining", evs)
	}
}

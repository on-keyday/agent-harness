package server

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// The agents: conditions (agents-condition spec): every way a task starts an
// agent, each refusal beside the same start inside the condition.

const (
	agSpawn  = protocol.Capability_Spawn
	agResume = protocol.Capability_Resume
	agExact  = protocol.Capability_ResumeExact
)

// startScopeOf bounds each named bit to "agents:"+list. The base is global, so
// a target is never what refuses.
func startScopeOf(t *testing.T, list string, bits ...protocol.Capability) authority.Scope {
	t.Helper()
	s := authority.Scope{Base: protocol.ScopeBase_Global}
	for _, b := range bits {
		c, err := authority.ParseAgentSet(list)
		if err != nil {
			t.Fatal(err)
		}
		base := protocol.ScopeBase_Global
		if b == agSpawn {
			base = protocol.ScopeBase_None
		}
		s.Overrides = append(s.Overrides, authority.ScopeOverride{Caps: b, Base: base, Cond: c})
	}
	return s
}

// boundCaller is a task holding caps over scope, and its connection.
func boundCaller(t *testing.T, h *TaskHandler, port string, caps protocol.Capability, scope authority.Scope) (objproto.ConnectionID, string) {
	t.Helper()
	id := h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: caps, Scope: scope}, "claude")
	cid := objproto.MustParseConnectionID("ws:127.0.0.1:" + port + "-1")
	recordTask(t, h, cid, id)
	return cid, id
}

func agentsRunner(t *testing.T, h *TaskHandler, profiles ...string) {
	t.Helper()
	now := time.Now()
	h.Registry.Add(&RunnerEntry{ID: tcid("R"), Identity: testRunnerID("R"), Hostname: "h", AllowedRoots: []string{"/r"},
		AgentProfiles: profiles, OneshotSessions: true, MaxTasks: 20, ActiveTasks: map[string]struct{}{},
		ConnectedAt: now, LastTaskActivity: now, Conn: openableConn{fakeConn: &fakeConn{autoSendStreams: true}, t: t}})
}

func openAs(h *TaskHandler, cid objproto.ConnectionID, oi *protocol.OpenInteractiveRequest, prompt string) protocol.OpenInteractiveResponse {
	p := pOf(h, cid)
	resp, _ := h.handleOpenInteractive(p, p.Held(), nil, oi, protocol.CallerOf(protocol.CallerKind_Agent), prompt)
	return resp
}

func wantOpen(t *testing.T, name string, r protocol.OpenInteractiveResponse, refused string) {
	t.Helper()
	if refused == "" {
		if r.Status != protocol.OpenInteractiveStatus_Ok {
			t.Errorf("%s: %v %q, want ok", name, r.Status, r.ErrorMsg)
		}
		return
	}
	if r.Status != protocol.OpenInteractiveStatus_AgentNotPermitted || !strings.Contains(string(r.ErrorMsg), refused) ||
		!strings.Contains(string(r.ErrorMsg), "your condition is agents:") {
		t.Errorf("%s: %v %q, want agent_not_permitted naming %s and the condition", name, r.Status, r.ErrorMsg, refused)
	}
}

func TestNewSessionUnderAnAgentSet(t *testing.T) {
	h := newTestHandler(t)
	agentsRunner(t, h, "claude", "bash")
	cid, _ := boundCaller(t, h, "9601", agSpawn, startScopeOf(t, "bash+args:-v", agSpawn))
	free, _ := boundCaller(t, h, "9602", agSpawn, authority.Scope{Base: protocol.ScopeBase_Global})
	shapes := map[string]func(agent string) *protocol.OpenInteractiveRequest{
		"foreground": func(a string) *protocol.OpenInteractiveRequest {
			oi := detachedOpen(0, 0)
			oi.SetAgentProfile([]byte(a))
			return oi
		},
		"oneshot": func(a string) *protocol.OpenInteractiveRequest {
			oi := detachedOpen(0, 0)
			oi.Run.PutKind(protocol.TaskKind_Oneshot)
			oi.SetAgentProfile([]byte(a))
			return oi
		},
		"stream": func(a string) *protocol.OpenInteractiveRequest {
			oi := detachedOpen(0, 0)
			oi.Run.PutKind(protocol.TaskKind_Stream)
			oi.SetAgentProfile([]byte(a))
			return oi
		},
		"background": bgOpen,
		"background oneshot": func(a string) *protocol.OpenInteractiveRequest {
			oi := bgOpen(a)
			oi.Run.PutKind(protocol.TaskKind_Oneshot)
			return oi
		},
	}
	for name, shape := range shapes {
		for _, c := range []struct {
			what, agent string
			args        []string
			prompt      string
			refused     string
		}{
			{"inside", "bash", []string{"-v"}, "go", ""},
			{"another agent", "claude", nil, "go", `"claude"`},
			{"an arg not written", "bash", []string{"--yolo"}, "go", "--yolo"},
			{"a prompt read as a flag", "bash", nil, "--no-firewall", "a prompt beginning"},
		} {
			before := len(h.Tasks.List(0))
			oi := shape(c.agent)
			oi.ExtraArgs = protocol.AgentArgsFromStrings(c.args)
			wantOpen(t, name+", "+c.what, openAs(h, cid, oi, c.prompt), c.refused)
			made := len(h.Tasks.List(0)) - before
			if (c.refused == "") != (made == 1) {
				t.Errorf("%s, %s: %d tasks were created", name, c.what, made)
			}
			oi = shape(c.agent)
			oi.ExtraArgs = protocol.AgentArgsFromStrings(c.args)
			wantOpen(t, name+", "+c.what+", unconditioned", openAs(h, free, oi, c.prompt), "")
		}
	}
}

// The agent is judged after it is resolved: an open naming none is judged on
// the one profile the runner offers.
func TestOpenNamingNoAgentIsJudgedOnTheResolvedOne(t *testing.T) {
	for _, c := range []struct{ offered, refused string }{{"bash", ""}, {"claude", `"claude"`}} {
		h := newTestHandler(t)
		agentsRunner(t, h, c.offered)
		cid, _ := boundCaller(t, h, "9603", agSpawn, startScopeOf(t, "bash", agSpawn))
		wantOpen(t, "a runner offering "+c.offered, openAs(h, cid, detachedOpen(0, 0), "go"), c.refused)
	}
}

func TestResumeUnderAnAgentSet(t *testing.T) {
	h := newTestHandler(t)
	agentsRunner(t, h, "claude", "bash")
	ended := func(agent string, args []string) string {
		id := h.Tasks.Create("/r", "first", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
			protocol.RunnerSelector{}, args, authority.Grant{Scope: authority.DefaultScope()}, agent)
		h.Tasks.Assign(id, testRunnerID("R"), RunnerHost{}, "/wt", nil, false)
		h.Tasks.Finish(id, 0, nil)
		return id
	}
	both := agResume | agExact
	bound, _ := boundCaller(t, h, "9611", both, startScopeOf(t, "bash", agResume, agExact))
	onlyExact, _ := boundCaller(t, h, "9612", agExact, startScopeOf(t, "bash", agExact))
	exactOpenBit, _ := boundCaller(t, h, "9613", both, startScopeOf(t, "bash", agResume))
	free, _ := boundCaller(t, h, "9614", both, authority.Scope{Base: protocol.ScopeBase_Global})

	resume := func(id, agent string, bg, exact bool) *protocol.OpenInteractiveRequest {
		oi := detachedOpen(0, 0)
		if bg {
			oi = bgOpen(agent)
		}
		oi.SetAgentProfile([]byte(agent))
		oi = resumeReq(id, oi)
		if exact {
			oi = exactOpen(t, id)
		}
		return oi
	}
	for _, c := range []struct {
		name          string
		cid           objproto.ConnectionID
		recorded, new string
		args          []string // recorded
		bg, exact     bool
		refused       string
	}{
		{"foreground, the named agent", bound, "claude", "bash", nil, false, false, ""},
		{"foreground, another", bound, "bash", "claude", nil, false, false, `"claude"`},
		{"background, the named agent", bound, "claude", "bash", nil, true, false, ""},
		{"background, another", bound, "bash", "claude", nil, true, false, `"claude"`},
		{"background, the recorded one", bound, "bash", "", nil, true, false, ""},
		{"background, a recorded one outside", bound, "claude", "", nil, true, false, `"claude"`},
		{"exact", onlyExact, "bash", "", nil, false, true, ""},
		{"exact, recorded agent outside", onlyExact, "claude", "", nil, false, true, `"claude"`},
		{"exact, recorded args outside", onlyExact, "bash", "", []string{"--yolo"}, false, true, "--yolo"},
		// A9: any held bit that permits this resume and admits the start.
		{"exact through the open exact bit", exactOpenBit, "claude", "", nil, false, true, ""},
		{"a changing resume is not exact's to admit", exactOpenBit, "bash", "claude", nil, false, false, `"claude"`},
		{"unconditioned", free, "bash", "claude", nil, false, false, ""},
	} {
		id := ended(c.recorded, c.args)
		r := openAs(h, c.cid, resume(id, c.new, c.bg, c.exact), map[bool]string{false: "go", true: ""}[c.exact])
		wantOpen(t, c.name, r, c.refused)
		if e, _ := h.Tasks.Get(id); c.refused != "" && (e.Status != protocol.TaskStatus_Succeeded || e.AgentProfile != c.recorded || e.Run != 1) {
			t.Errorf("%s: a refused resume changed the task: %v %q run %d", c.name, e.Status, e.AgentProfile, e.Run)
		}
	}
}

// Anti-goal: a path no handler judges starts nothing. The store refuses by
// itself a creation under a conditioned creator and a resume whose permit
// does not admit it.
func TestTaskStoreRefusesAStartNobodyJudged(t *testing.T) {
	h := newTestHandler(t)
	_, creator := boundCaller(t, h, "9621", agSpawn|agResume, startScopeOf(t, "bash", agSpawn, agResume))
	cid := objproto.MustParseConnectionID("ws:127.0.0.1:9621-1")
	run := RunSpec{Mode: protocol.RunMode_Background, Cond: RunConditions{Deadline: time.Hour}}
	create := func(by protocol.TaskID, agent string) error {
		_, err := h.Tasks.CreateWithinLimits(nil, "/r", "go", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), by, "",
			protocol.RunnerSelector{}, nil, authority.Grant{}, agent, run)
		return err
	}
	if err := create(taskIDFromHex(creator), "bash"); err != nil {
		t.Errorf("inside: %v", err)
	}
	if err := create(taskIDFromHex(creator), "claude"); !errors.As(err, new(*AgentRefusedError)) {
		t.Errorf("outside: %v", err)
	}
	if err := create(protocol.TaskID{}, "claude"); err != nil {
		t.Errorf("the operator: %v", err)
	}
	if err := create(taskIDFromHex(newTaskID()), "bash"); !errors.As(err, new(*AgentRefusedError)) {
		t.Errorf("a creator the store does not hold: %v", err)
	}

	id := endedBG(t, h, protocol.TaskKind_Interactive)
	resume := func(by gate.Permit[gate.ResumeTarget], agent string) error {
		_, err := h.Tasks.Resume(gate.ResumeBy(by), nil, id, "go", nil, protocol.RunnerSelector{}, "", protocol.CallerOf(protocol.CallerKind_Agent),
			GrantUpdate{}, protocol.TaskKind_Interactive, agent, taskIDFromHex(creator), false, run)
		return err
	}
	permit, ok := pOf(h, cid).RequireResumeTarget(false, id)
	if !ok {
		t.Fatal("no resume permit")
	}
	if err := resume(permit, "claude"); !errors.As(err, new(*AgentRefusedError)) {
		t.Errorf("resume outside: %v", err)
	}
	if err := resume(gate.Permit[gate.ResumeTarget]{}, "bash"); err == nil {
		t.Error("a permit no gate minted resumed a task")
	}
	if err := resume(permit, "bash"); err != nil {
		t.Errorf("resume inside: %v", err)
	}
}

// A re-grant and a rename go through resume's reach and start nothing (A10).
func TestAgentSetOnResumeLeavesRegrantReach(t *testing.T) {
	h := newTestHandler(t)
	cid, id := boundCaller(t, h, "9631", agResume, startScopeOf(t, "bash", agResume))
	kid := h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), taskIDFromHex(id), "",
		protocol.RunnerSelector{}, nil, authority.Grant{}, "claude")
	if !pOf(h, cid).ResumeTargetAllowed(false, kid) {
		t.Error("a condition on which agent is started took away the reach over the child")
	}
}

func TestScheduleUnderAnAgentSet(t *testing.T) {
	const sched = protocol.Capability_ScheduleEdit | protocol.Capability_ScheduleRun
	grant := func(e *schedEnv, bits ...protocol.Capability) authority.Grant {
		g := authority.Grant{Caps: sched | agSpawn | agResume | agExact, Scope: startScopeOf(t, "bash+args:-v", bits...),
			DelegateScope: authority.Scope{Base: protocol.ScopeBase_Global}}
		return g
	}
	all := []protocol.Capability{agSpawn, agResume, agExact}
	spec := func(agent string, args ...string) *protocol.ScheduleSpec {
		sp := createSpec()
		sp.Grant.PutCaps(protocol.Capability_None)
		sp.SetAgentProfile([]byte(agent))
		if len(args) > 0 {
			sp.SetExtraArgsPresent(true)
			sp.SetExtraArgs(protocol.AgentArgsFromStrings(args))
		}
		return sp
	}
	want := func(name string, r protocol.ScheduleResponse, refused string) {
		t.Helper()
		if refused == "" && r.Status != protocol.ScheduleStatus_Ok {
			t.Errorf("%s: %v %q, want ok", name, r.Status, r.Message)
		}
		if refused != "" && (r.Status != protocol.ScheduleStatus_AgentNotPermitted || !strings.Contains(string(r.Message), refused)) {
			t.Errorf("%s: %v %q, want agent_not_permitted naming %s", name, r.Status, r.Message, refused)
		}
	}
	e := newSchedEnv(t)
	e.addCandidate("claude", "bash")
	conn, self := e.agent(t, grant(e, all...))
	cid := conn.ConnectionID()

	want("new, inside", e.create(t, cid, spec("bash", "-v"), "go"), "")
	want("new, another agent", e.create(t, cid, spec("claude"), "go"), `"claude"`)
	want("new, an arg not written", e.create(t, cid, spec("bash", "--yolo"), "go"), "--yolo")
	want("new, a prompt read as a flag", e.create(t, cid, spec("bash"), "-p"), "a prompt beginning")
	if n := len(e.store.List()); n != 1 {
		t.Fatalf("%d schedules stored, want the one inside", n)
	}
	id := e.store.List()[0].ID

	// An edit is judged on the schedule as it would be stored.
	toClaude := &protocol.ScheduleSpec{}
	toClaude.SetAgentPresent(true)
	toClaude.SetAgentProfile([]byte("claude"))
	want("edit to another agent", e.edit(t, cid, id, toClaude, ""), `"claude"`)
	cron := &protocol.ScheduleSpec{}
	cron.SetCronPresent(true)
	cron.SetCron([]byte("5 9 * * *"))
	want("edit of the time, inside", e.edit(t, cid, id, cron, ""), "")
	other := e.seed(t, 40, protocol.ScheduleTaskState_PendingCreate, "", self) // agent claude, args --a
	want("edit of the time of one outside", e.edit(t, cid, other.ID, cron, ""), `"claude"`)

	// A firing by hand is judged on what is stored; nothing fires.
	want("run, outside", e.call(t, conn, protocol.TaskControlKind_ScheduleRun, other.ID), `"claude"`)
	if len(e.fires) != 0 {
		t.Fatalf("a refused run fired %v", e.fires)
	}
	want("run, inside", e.call(t, conn, protocol.TaskControlKind_ScheduleRun, id), "")
	if !slices.Equal(e.fires, []string{id}) {
		t.Errorf("fired %v, want %s", e.fires, id)
	}

	// Bound to a task it resumes, so the resume bits' condition decides.
	task := e.terminal(t, protocol.RunMode_Background, "")
	bound := e.seed(t, 41, protocol.ScheduleTaskState_Bound, task, self)
	want("run of a bound one, outside", e.call(t, conn, protocol.TaskControlKind_ScheduleRun, bound.ID), `"claude"`)
	spawnOnly, _ := e.agent(t, grant(e, agSpawn))
	want("run of a bound one under an unconditioned resume", e.call(t, spawnOnly, protocol.TaskControlKind_ScheduleRun, bound.ID), "")
}

// A timer firing starts what was stored, whatever its creator holds now (A11),
// also under a name no runner offers: the task is made and waits.
func TestTimerFiringIsNotJudgedAgain(t *testing.T) {
	s, _ := newFireServer(t, t.TempDir())
	creator := s.tasks.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: agSpawn, Scope: startScopeOf(t, "bash", agSpawn)}, "bash")
	s.registry.Add(&RunnerEntry{ID: tcid("R"), Identity: testRunnerID("R"), Hostname: "h", AllowedRoots: []string{"/repo"},
		AgentProfiles: []string{"bash"}, MaxTasks: 4, ActiveTasks: map[string]struct{}{}, ConnectedAt: time.Now(), LastTaskActivity: time.Now(), Conn: stubConn{}})
	sc := fireTestSchedule(1, protocol.ScheduleTaskState_PendingCreate, "")
	sc.Creator, sc.Agent = creator, "gone"
	putSchedule(t, s, sc)
	if o := s.fireSchedule(sc.ID, sc.NextAt, false); o != protocol.ScheduleOutcome_Fired {
		t.Fatalf("outcome %v, history %+v", o, getSched(t, s, sc.ID).History)
	}
	e, ok := s.tasks.Get(getSched(t, s, sc.ID).TaskID)
	if !ok || e.AgentProfile != "gone" || !slices.Equal(e.ExtraArgs, []string{"--a"}) || e.Status != protocol.TaskStatus_Queued {
		t.Fatalf("task %+v", e)
	}
	if w := s.taskHandler.waitReasonFor(operatorRunnerView(s.taskHandler), e); w != protocol.WaitReason_LacksAgent {
		t.Errorf("wait reason %v, want lacks_agent", w)
	}
}

// issue decide: the args the filer stored are judged against the decider, and
// a refusal leaves the issue open with no task.
func TestIssueDecideUnderAnAgentSet(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	decider := s.tasks.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: agSpawn | agResume, Scope: startScopeOf(t, "claude+args:-v", agSpawn, agResume)}, "claude")
	cid := objproto.MustParseConnectionID("ws:127.0.0.1:9641-1")
	recordTask(t, s.taskHandler, cid, decider)
	p := pOf(s.taskHandler, cid)
	input := func(task string) IssueDecideInput {
		in := IssueDecideInput{Proposal: -1, Text: "go", DeciderCaller: protocol.CallerOf(protocol.CallerKind_Agent), Decider: taskIDFromHex(decider), Task: task}
		var ok bool
		if task == "" {
			in.Permit, ok = gate.FromDecision(p, authority.Grant{}, false)
		} else if target, reach := p.RequireResumeTarget(false, task); reach {
			in.Permit, ok = gate.FromResumeDecision(target, authority.Grant{}, false)
		}
		if !ok {
			t.Fatal("no permit for the decider")
		}
		return in
	}
	for _, resume := range []bool{false, true} {
		for _, c := range []struct {
			name    string
			stored  []string
			agent   string // the decision's own
			refused string
		}{
			{"inside", []string{"-v"}, "", ""},
			{"stored args outside", []string{"--yolo"}, "", "--yolo"},
			{"another agent", nil, "bash", `"bash"`},
		} {
			name := c.name + map[bool]string{true: ", --task"}[resume]
			task := ""
			if resume {
				task = terminalTask(t, s)
			}
			id := putIssue(t, s, Issue{AgentArgs: c.stored})
			in := input(task)
			in.Agent = c.agent
			before := len(s.tasks.List(0))
			got, st, msg := s.decideIssue(id, in)
			if c.refused == "" {
				if st != protocol.IssueStatus_Ok || got == "" {
					t.Errorf("%s: %v %q", name, st, msg)
				}
				continue
			}
			if st != protocol.IssueStatus_AgentNotPermitted || !strings.Contains(msg, c.refused) {
				t.Errorf("%s: %v %q, want agent_not_permitted naming %s", name, st, msg, c.refused)
			}
			if i := getIssue(t, s, id); i.State != protocol.IssueState_Open || len(s.tasks.List(0)) != before {
				t.Errorf("%s: the issue is %v and %d tasks appeared", name, i.State, len(s.tasks.List(0))-before)
			}
			if task != "" {
				if e, _ := s.tasks.Get(task); e.Run != 1 {
					t.Errorf("%s: the task was resumed", name)
				}
			}
		}
	}
}

// Every transcript request of a conditioned holder names the stores, and one is
// not sent to a runner that does not say it honours the list.
func TestTranscriptStoresReachTheRunner(t *testing.T) {
	cond, err := authority.ParseStoreSet("claude")
	if err != nil {
		t.Fatal(err)
	}
	limited := authority.Scope{Base: protocol.ScopeBase_Global, Overrides: []authority.ScopeOverride{
		{Caps: protocol.Capability_TranscriptRead, Base: protocol.ScopeBase_Global, Cond: cond}}}
	unread := authority.Scope{Base: protocol.ScopeBase_Global, Overrides: []authority.ScopeOverride{
		{Caps: protocol.Capability_TranscriptRead, Base: protocol.ScopeBase_Global, Cond: &authority.Condition{}}}}
	requests := map[protocol.TranscriptOp]func(*protocol.TaskControlRequest, protocol.TaskID){
		protocol.TranscriptOp_Sessions: func(r *protocol.TaskControlRequest, id protocol.TaskID) {
			r.Header.Kind = protocol.TaskControlKind_TranscriptList
			r.SetTranscriptList(protocol.TranscriptListRequest{TaskId: id})
		},
		protocol.TranscriptOp_Get: func(r *protocol.TaskControlRequest, id protocol.TaskID) {
			b := protocol.TranscriptGetRequest{TaskId: id}
			b.SetSession([]byte("s"))
			r.Header.Kind = protocol.TaskControlKind_TranscriptGet
			r.SetTranscriptGet(b)
		},
		protocol.TranscriptOp_Messages: func(r *protocol.TaskControlRequest, id protocol.TaskID) { // no session: the newest
			b := protocol.TranscriptMessagesRequest{TaskId: id}
			b.Params.Last = 1
			b.Params.Roles.SetAssistant(true)
			r.Header.Kind = protocol.TaskControlKind_TranscriptMessages
			r.SetTranscriptMessages(b)
		},
		protocol.TranscriptOp_Timing: func(r *protocol.TaskControlRequest, id protocol.TaskID) {
			b := protocol.TranscriptTimingRequest{TaskId: id}
			b.Params.Top = 1
			r.Header.Kind = protocol.TaskControlKind_TranscriptTiming
			r.SetTranscriptTiming(b)
		},
		protocol.TranscriptOp_Usage: func(r *protocol.TaskControlRequest, id protocol.TaskID) {
			r.Header.Kind = protocol.TaskControlKind_TranscriptUsage
			r.SetTranscriptUsage(protocol.TranscriptUsageRequest{TaskId: id})
		},
	}
	statusOf := func(r protocol.TaskControlResponse) protocol.TranscriptStatus {
		for _, a := range []*protocol.TranscriptResponse{r.TranscriptList(), r.TranscriptGet(), r.TranscriptMessages(), r.TranscriptTiming(), r.TranscriptUsage()} {
			if a != nil {
				return a.Status
			}
		}
		t.Fatalf("no transcript answer in %+v", r)
		return 0
	}
	for op, fill := range requests {
		for _, c := range []struct {
			name    string
			scope   authority.Scope
			honours bool
			want    protocol.TranscriptStatus
			present bool
			stores  string
		}{
			{"conditioned", limited, true, protocol.TranscriptStatus_Ok, true, "claude"},
			{"conditioned, a runner from before", limited, false, protocol.TranscriptStatus_RunnerUnsupported, false, ""},
			{"an unreadable condition names none", unread, true, protocol.TranscriptStatus_Ok, true, ""},
			{"unconditioned", authority.Scope{Base: protocol.ScopeBase_Global}, true, protocol.TranscriptStatus_Ok, false, ""},
			{"unconditioned, a runner from before", authority.Scope{Base: protocol.ScopeBase_Global}, false, protocol.TranscriptStatus_Ok, false, ""},
		} {
			f := newTranscriptServerFixture(t, true, func(e *RunnerEntry) {
				e.TranscriptMessages, e.TranscriptTiming, e.TranscriptUsage, e.TranscriptStores = true, true, true, c.honours
			})
			conn := f.agentCaller(t, protocol.Capability_TranscriptRead, c.scope)
			req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{RequestId: 9}}
			fill(req, hexToTaskID(t, f.taskHex))
			f.runner.nextStreamID, conn.nextStreamID = 100, 200
			f.h.Handle(conn, encodeTaskControlRequest(t, req))
			if st := statusOf(lastTaskControlResponse(t, conn)); st != c.want {
				t.Errorf("%v, %s: %v, want %v", op, c.name, st, c.want)
			}
			sent := f.sentTranscriptRequests(t)
			if c.want != protocol.TranscriptStatus_Ok {
				if len(sent) != 0 {
					t.Errorf("%v, %s: %d requests reached the runner", op, c.name, len(sent))
				}
				continue
			}
			if len(sent) != 1 {
				t.Fatalf("%v, %s: %d requests reached the runner", op, c.name, len(sent))
			}
			var names []string
			if s := sent[0].Stores(); s != nil {
				for _, n := range s.Stores {
					names = append(names, string(n.Bytes))
				}
			}
			if sent[0].Op != op || sent[0].StoresPresent() != c.present || strings.Join(names, ",") != c.stores {
				t.Errorf("%v, %s: op %v present=%v stores %q", op, c.name, sent[0].Op, sent[0].StoresPresent(), names)
			}
		}
	}
	// The zero value reads nothing, so a caller that forgot the check does not
	// read everything.
	if kinds, lim := (gate.TranscriptStores{}).Limited(); !lim || len(kinds) != 0 {
		t.Errorf("zero TranscriptStores: %q limited=%v", kinds, lim)
	}
}

func TestRunnerEntryRecordsTranscriptStoresFromHello(t *testing.T) {
	hello := protocol.RunnerHello{Version: 3}
	var f protocol.RunnerFeatures
	f.SetTranscriptUsage(true)
	hello.SetFeatures(f)
	if runnerEntryFromHello(tcid("R"), hello, 1, time.Now()).TranscriptStores {
		t.Fatal("a runner from before reads as honouring the list")
	}
	f.SetTranscriptStores(true)
	hello.SetFeatures(f)
	if !runnerEntryFromHello(tcid("R"), hello, 1, time.Now()).TranscriptStores {
		t.Fatal("TranscriptStores not set from the hello")
	}
}

// The stored forms: the WAL's condition record, and a schedule's grant and
// args across a reload of its store.
func TestAgentConditionsAreStored(t *testing.T) {
	stores, err := authority.ParseStoreSet("claude,codex")
	if err != nil {
		t.Fatal(err)
	}
	scope := startScopeOf(t, "a%2Cb,bash+args:--m:x%20y,-v", agSpawn, agResume)
	scope.Overrides = append(scope.Overrides, authority.ScopeOverride{Caps: protocol.Capability_TranscriptRead, Base: protocol.ScopeBase_Global, Cond: stores})
	for _, o := range scope.Overrides {
		if back := conditionFromWAL(conditionToWAL(o.Cond)); back == nil || back.Kind != o.Cond.Kind || back.Spec() != o.Cond.Spec() {
			t.Errorf("WAL: %v came back as %v", o.Cond, back)
		}
	}
	// A stored body that cannot be read admits nothing, never everything.
	bad := conditionToWAL(scope.Overrides[0].Cond)
	bad.Agents = []string{"*"}
	if back := conditionFromWAL(bad); back == nil || back.RefuseStart(authority.AgentStart{Agent: "bash"}) == nil {
		t.Errorf("an unreadable stored condition admits bash: %v", back)
	}

	path := filepath.Join(t.TempDir(), "schedules.json")
	st, err := LoadScheduleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	sc := fireTestSchedule(1, protocol.ScheduleTaskState_PendingCreate, "")
	sc.Grant.Scope = scope
	if err := st.Put(sc); err != nil {
		t.Fatal(err)
	}
	st, err = LoadScheduleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := st.Get(sc.ID)
	for i, o := range got.Grant.Scope.Overrides {
		if o.Cond == nil || o.Cond.Spec() != scope.Overrides[i].Cond.Spec() {
			t.Errorf("schedule store: %v came back as %v", scope.Overrides[i].Cond, o.Cond)
		}
	}
	if len(got.Grant.Scope.Overrides) != len(scope.Overrides) {
		t.Errorf("schedule store kept %d of %d overrides", len(got.Grant.Scope.Overrides), len(scope.Overrides))
	}
}

package server

import (
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// What a request that starts a task does with a part it does not name, names,
// or names as zero (docs/superpowers/specs/2026-12-30-shared-start-parameters-design.md
// §5). The expectations were taken from the code before the requests shared
// GrantBlock and RunOptions and must not change with the wire layout, which
// only start_params_build_test.go knows.

func ptrTo[T any](v T) *T { return &v }

func grantText(g authority.Grant) string {
	scope := func(s authority.Scope) string {
		out := fmt.Sprintf("%v ids=%d", s.Base, len(s.IDs))
		for _, o := range s.Overrides {
			out += fmt.Sprintf(" +%v:%v", o.Caps, o.Base)
		}
		return out
	}
	limit := func(l protocol.SpawnLimit) string {
		if !l.Limited() {
			return "unlimited"
		}
		return fmt.Sprint(l.Value())
	}
	return fmt.Sprintf("caps=%v scope=[%s] dcaps=%v dscope=[%s] depth=%s max=%s",
		g.Caps, scope(g.Scope), g.DelegateCaps, scope(g.DelegateScope), limit(g.SpawnDepth), limit(g.MaxDescendants))
}

var (
	// recordedGrant is what a resumed task, an edited schedule or a re-keyed
	// credential holds before the request.
	recordedGrant = authority.Grant{Caps: protocol.Capability_FileRead, Scope: authority.Scope{Base: protocol.ScopeBase_Global},
		DelegateCaps: protocol.Capability_FileRead, DelegateScope: authority.Scope{Base: protocol.ScopeBase_Global},
		SpawnDepth: authority.LimitOf(7), MaxDescendants: authority.LimitOf(9)}
	namedGrant = authority.Grant{Caps: protocol.Capability_FileRead | protocol.Capability_FileWrite, Scope: authority.Scope{Base: protocol.ScopeBase_None},
		DelegateCaps: protocol.Capability_FileWrite, DelegateScope: authority.Scope{Base: protocol.ScopeBase_None},
		SpawnDepth: authority.LimitOf(3), MaxDescendants: authority.LimitOf(4)}
	zeroGrant = authority.Grant{Scope: authority.DefaultScope(), DelegateScope: authority.DefaultScope()}
)

// grantParams is each part of the authority: naming it from a grant, and
// copying it between grants.
var grantParams = []struct {
	name string
	from func(p *grantParts, g authority.Grant)
	put  func(to *authority.Grant, g authority.Grant)
}{
	{"caps", func(p *grantParts, g authority.Grant) { p.caps = &g.Caps }, func(to *authority.Grant, g authority.Grant) { to.Caps = g.Caps }},
	{"scope", func(p *grantParts, g authority.Grant) { p.scope = &g.Scope }, func(to *authority.Grant, g authority.Grant) { to.Scope = g.Scope }},
	{"delegate caps", func(p *grantParts, g authority.Grant) { p.dcaps = &g.DelegateCaps }, func(to *authority.Grant, g authority.Grant) { to.DelegateCaps = g.DelegateCaps }},
	{"delegate scope", func(p *grantParts, g authority.Grant) { p.dscope = &g.DelegateScope }, func(to *authority.Grant, g authority.Grant) { to.DelegateScope = g.DelegateScope }},
	{"spawn depth", func(p *grantParts, g authority.Grant) { p.depth = &g.SpawnDepth }, func(to *authority.Grant, g authority.Grant) { to.SpawnDepth = g.SpawnDepth }},
	{"max descendants", func(p *grantParts, g authority.Grant) { p.max = &g.MaxDescendants }, func(to *authority.Grant, g authority.Grant) { to.MaxDescendants = g.MaxDescendants }},
}

// paramsTask is an ended background task holding recordedGrant.
func paramsTask(t *testing.T, h *TaskHandler, kind protocol.TaskKind, spec RunSpec) string {
	t.Helper()
	spec.Mode = protocol.RunMode_Background
	if spec.Cond.Deadline == 0 {
		spec.Cond.Deadline = 3 * time.Hour
	}
	id, err := h.Tasks.CreateWithinLimits(gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), "/r", "first", kind,
		protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, recordedGrant, "claude", spec)
	if err != nil {
		t.Fatal(err)
	}
	h.Tasks.Cancel(id, protocol.EndReason_Cancelled, protocol.TaskID{})
	return id
}

func grantOfTask(t *testing.T, h *TaskHandler, id string) authority.Grant {
	t.Helper()
	e, ok := h.Tasks.Get(id)
	if !ok {
		t.Fatalf("task %s missing", id)
	}
	return e.Grant()
}

func openedID(t *testing.T, r protocol.OpenInteractiveResponse) string {
	t.Helper()
	if r.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("open: %v %q", r.Status, r.ErrorMsg)
	}
	return hex.EncodeToString(r.TaskId.Id[:])
}

// decideParts sends a decide naming g and run, onto task ("" = create), and
// returns what the store would be handed.
func decideParts(t *testing.T, recordDefault bool, task func(h *TaskHandler) string, g grantParts, run runParts) (IssueDecideInput, authority.Grant) {
	t.Helper()
	e := newIssueEnv(t)
	e.h.RecordDefault = recordDefault
	var id string
	if task != nil {
		id = task(e.h)
	}
	r := issueResp(t, e.decideWith(t, e.operator(), e.seedIssue(t, "t", ""), func(r *protocol.IssueDecideRequest) {
		g.onDecide(r)
		run.onDecide(r)
		if id != "" {
			r.SetTaskPresent(true)
			r.SetTaskId(hexToTaskID(t, id))
		}
	}))
	if r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("decide: %v %q", r.Status, r.Message)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	in := e.decided[0]
	got := in.Permit.Grant()
	if id != "" { // as decideIssue writes a resume: a limit only when named
		if !in.SpawnDepthNamed {
			got.SpawnDepth = recordedGrant.SpawnDepth
		}
		if !in.MaxDescendantsNamed {
			got.MaxDescendants = recordedGrant.MaxDescendants
		}
	}
	return in, got
}

func TestStartParamsGrant(t *testing.T) {
	limitsKept := zeroGrant
	limitsKept.SpawnDepth, limitsKept.MaxDescendants = recordedGrant.SpawnDepth, recordedGrant.MaxDescendants

	plain := func(h *TaskHandler) string { return paramsTask(t, h, protocol.TaskKind_Interactive, RunSpec{}) }
	setSchedule := func(e *schedEnv) Schedule {
		sc := e.seed(t, 1, protocol.ScheduleTaskState_PendingCreate, "", "")
		if err := e.store.Update(sc.ID, func(s *Schedule) error { s.Grant = recordedGrant; return nil }); err != nil {
			t.Fatal(err)
		}
		return sc
	}

	for _, path := range []struct {
		name   string
		absent authority.Grant // what the target holds when nothing is named
		do     func(t *testing.T, p grantParts) authority.Grant
	}{
		{"open, new task", zeroGrant, func(t *testing.T, p grantParts) authority.Grant {
			h := newTestHandler(t)
			req := bgOpen("claude")
			p.onOpen(req)
			return grantOfTask(t, h, openedID(t, openBG(h, req, "p")))
		}},
		{"open, resume", recordedGrant, func(t *testing.T, p grantParts) authority.Grant {
			h := newTestHandler(t)
			req := resumeReq(plain(h), bgOpen("claude"))
			p.onOpen(req)
			return grantOfTask(t, h, openedID(t, openBG(h, req, "p")))
		}},
		{"schedule create", zeroGrant, func(t *testing.T, p grantParts) authority.Grant {
			e := newSchedEnv(t)
			e.addCandidate("claude")
			sp := bareSpec()
			p.onSpec(sp)
			r := e.create(t, schedOpConn(e.h).ConnectionID(), sp, "p")
			if r.Status != protocol.ScheduleStatus_Ok {
				t.Fatalf("create: %v %q", r.Status, r.Message)
			}
			return e.stored(t, schedIDHex(r.Id)).Grant
		}},
		{"schedule create over a task", recordedGrant, func(t *testing.T, p grantParts) authority.Grant {
			e := newSchedEnv(t)
			e.addCandidate("claude")
			sp := bindSpec(t, bareSpec(), plain(e.h))
			p.onSpec(sp)
			r := e.create(t, schedOpConn(e.h).ConnectionID(), sp, "p")
			if r.Status != protocol.ScheduleStatus_Ok {
				t.Fatalf("create: %v %q", r.Status, r.Message)
			}
			return e.stored(t, schedIDHex(r.Id)).Grant
		}},
		{"schedule edit", recordedGrant, func(t *testing.T, p grantParts) authority.Grant {
			e := newSchedEnv(t)
			e.addCandidate("claude")
			sc := setSchedule(e)
			sp := &protocol.ScheduleSpec{}
			sp.SetCronPresent(true)
			sp.SetCron([]byte("0 8 * * *")) // an edit naming nothing else is still an edit
			p.onSpec(sp)
			if r := e.edit(t, schedOpConn(e.h).ConnectionID(), sc.ID, sp, ""); r.Status != protocol.ScheduleStatus_Ok {
				t.Fatalf("edit: %v %q", r.Status, r.Message)
			}
			return e.stored(t, sc.ID).Grant
		}},
		{"issue decide, new task", zeroGrant, func(t *testing.T, p grantParts) authority.Grant {
			_, g := decideParts(t, false, nil, p, runParts{})
			return g
		}},
		{"issue decide over a task", limitsKept, func(t *testing.T, p grantParts) authority.Grant {
			_, g := decideParts(t, false, plain, p, runParts{})
			return g
		}},
		{"caps set", recordedGrant, func(t *testing.T, p grantParts) authority.Grant {
			h := newTestHandler(t)
			id := plain(h)
			req := protocol.SetCapsRequest{TaskId: hexToTaskID(t, id)}
			p.onSetCaps(&req)
			sendSetCaps(t, h, opConnAt(h, "9981"), req) // naming nothing is refused; the grant is what counts
			return grantOfTask(t, h, id)
		}},
		{"caps set --also-schedule", recordedGrant, func(t *testing.T, p grantParts) authority.Grant {
			e := newSchedEnv(t)
			e.addCandidate("claude")
			id := plain(e.h)
			sc := e.seed(t, 1, protocol.ScheduleTaskState_Bound, id, "")
			if err := e.store.Update(sc.ID, func(s *Schedule) error { s.Grant = recordedGrant; return nil }); err != nil {
				t.Fatal(err)
			}
			req := protocol.SetCapsRequest{TaskId: hexToTaskID(t, id), ScheduleWrite: protocol.ScheduleGrantWrite_AlsoSchedule}
			p.onSetCaps(&req)
			sendSetCaps(t, e.h, schedOpConn(e.h), req)
			task, stored := grantOfTask(t, e.h, id), e.stored(t, sc.ID).Grant
			if grantText(task) != grantText(stored) {
				t.Errorf("task holds %s\nschedule holds %s", grantText(task), grantText(stored))
			}
			return stored
		}},
		{"credential issue", zeroGrant, func(t *testing.T, p grantParts) authority.Grant {
			h := newTestHandler(t)
			op := credTestConn()
			recordOperator(h, op.ConnectionID())
			_, pub := newCredentialKey(t)
			req := protocol.CredentialIssueRequest{Pubkey: pub, TtlMs: ttlMs(time.Hour)}
			req.SetName([]byte("ci"))
			p.onIssue(&req)
			r, resp := issue(t, h, op, req)
			wantCredStatus(t, "issue", r, resp, protocol.CredentialStatus_Ok)
			return grantOfTask(t, h, hex.EncodeToString(r.TaskId.Id[:]))
		}},
		{"credential re-key", recordedGrant, func(t *testing.T, p grantParts) authority.Grant {
			h := newTestHandler(t)
			op := credTestConn()
			recordOperator(h, op.ConnectionID())
			_, pub := newCredentialKey(t)
			id, _ := issueCredential(t, h.Tasks, recordedGrant, pub, time.Now().Add(time.Hour))
			_, pub2 := newCredentialKey(t)
			req := rekeyRequest(id, pub2, ttlMs(time.Hour))
			p.onRekey(&req)
			r, resp := rekey(t, h, op, req)
			wantCredStatus(t, "re-key", r, resp, protocol.CredentialStatus_Ok)
			return grantOfTask(t, h, id)
		}},
	} {
		t.Run(path.name, func(t *testing.T) {
			check := func(what string, p grantParts, want authority.Grant) {
				t.Helper()
				if got := path.do(t, p); grantText(got) != grantText(want) {
					t.Errorf("%s:\n got %s\nwant %s", what, grantText(got), grantText(want))
				}
			}
			check("nothing named", grantParts{}, path.absent)
			for _, part := range grantParams {
				for what, from := range map[string]authority.Grant{"named": namedGrant, "named zero": zeroGrant} {
					var p grantParts
					part.from(&p, from)
					want := path.absent
					part.put(&want, from)
					check(part.name+" "+what, p, want)
				}
			}
			all := namedGrant
			all.Scope.Overrides = []authority.ScopeOverride{{Caps: protocol.Capability_FileRead, Base: protocol.ScopeBase_Subtree}}
			var p grantParts
			for _, part := range grantParams {
				part.from(&p, all)
			}
			check("everything named, with an override", p, all)
		})
	}
}

// bareSpec is a schedule create that names no authority and, of the run, only
// the deadline a create must have.
func bareSpec() *protocol.ScheduleSpec {
	sp := &protocol.ScheduleSpec{}
	sp.SetCronPresent(true)
	sp.SetCron([]byte("0 9 * * *"))
	sp.SetTzPresent(true)
	sp.SetTz([]byte("UTC"))
	sp.SetRepoPresent(true)
	sp.SetRepoPath([]byte("/r"))
	sp.SetAgentPresent(true)
	sp.SetAgentProfile([]byte("claude"))
	runParts{deadline: ptrTo(hourMs)}.onSpec(sp)
	return sp
}

const (
	minuteMs = uint64(60_000)
	hourMs   = 60 * minuteMs
)

// startedRun is a run as a path stored it.
type startedRun struct {
	Kind   protocol.TaskKind
	Record bool
	NoPTY  bool
	Layout string
	Cond   RunConditions
}

func startedRunOf(kind protocol.TaskKind, record, noPTY bool, l *LayoutChoice, c RunConditions) startedRun {
	half := func(b *bool) string {
		if b == nil {
			return "-"
		}
		return fmt.Sprint(*b)
	}
	out := startedRun{Kind: kind, Record: record, NoPTY: noPTY, Layout: "none", Cond: c}
	if l != nil {
		out.Layout = "worktree " + half(l.Worktree) + " inject " + half(l.Inject)
	}
	return out
}

func TestStartParamsRun(t *testing.T) {
	recorded := RunSpec{Mode: protocol.RunMode_Background, Record: true, Layout: &LayoutChoice{Worktree: ptrTo(true), Inject: ptrTo(true)},
		Cond: RunConditions{Deadline: 3 * time.Hour, Quiet: 7 * time.Minute, Blocked: 8 * time.Minute, QueueTimeout: 9 * time.Minute,
			TurnEnd: protocol.TurnEndSignal_Quiet, Rows: 30, Cols: 90}}
	fresh := func(deadline, queue time.Duration) startedRun {
		return startedRun{Kind: protocol.TaskKind_Interactive, Record: true, Layout: "none", Cond: RunConditions{Deadline: deadline, QueueTimeout: queue,
			Quiet: defaultQuiet, Blocked: defaultBlocked, TurnEnd: protocol.TurnEndSignal_Any}}
	}
	ofTask := func(t *testing.T, h *TaskHandler, id string) startedRun {
		e, ok := h.Tasks.Get(id)
		if !ok {
			t.Fatalf("task %s missing", id)
		}
		return startedRunOf(e.Kind, e.Record, e.NoPTY, e.Layout, e.Cond)
	}
	open := func(p runParts) *protocol.OpenInteractiveRequest {
		req := detachedOpen(0, 0)
		req.SetRunModeSet(true)
		req.SetBackground(true)
		req.SetAgentProfile([]byte("claude"))
		p.onOpen(req)
		return req
	}
	decide := func(task func(h *TaskHandler) string) func(t *testing.T, p runParts) startedRun {
		return func(t *testing.T, p runParts) startedRun {
			in, _ := decideParts(t, true, task, grantParts{}, p)
			s := in.runSpec()
			return startedRunOf(in.kind(), s.Record, s.NoPTY, s.Layout, s.Cond)
		}
	}

	for _, path := range []struct {
		name   string
		absent startedRun
		// deadline: the path refuses a run that names none, so it is always named.
		deadline bool
		// keeps: an unnamed part is the stored one, and a named zero of quiet,
		// blocked or turn end is the default.
		do func(t *testing.T, p runParts) startedRun
	}{
		{"open, new task", fresh(time.Hour, 0), true, func(t *testing.T, p runParts) startedRun {
			h := newTestHandler(t)
			h.RecordDefault = true
			return ofTask(t, h, openedID(t, openBG(h, open(p), "p")))
		}},
		{"open, resume", fresh(time.Hour, 0), true, func(t *testing.T, p runParts) startedRun {
			h := newTestHandler(t)
			h.RecordDefault = true
			req := resumeReq(paramsTask(t, h, protocol.TaskKind_Interactive, recorded), open(p))
			return ofTask(t, h, openedID(t, openBG(h, req, "p")))
		}},
		{"schedule create", fresh(time.Hour, 0), true, func(t *testing.T, p runParts) startedRun {
			e := newSchedEnv(t)
			e.h.RecordDefault = true
			e.addCandidate("claude")
			sp := bareSpec()
			p.onSpec(sp)
			r := e.create(t, schedOpConn(e.h).ConnectionID(), sp, "p")
			if r.Status != protocol.ScheduleStatus_Ok {
				t.Fatalf("create: %v %q", r.Status, r.Message)
			}
			s := e.stored(t, schedIDHex(r.Id))
			return startedRunOf(s.runKind(), s.Run.Record, s.Run.NoPTY, s.Run.Layout, s.Run.Cond)
		}},
		{"schedule edit", startedRunOf(protocol.TaskKind_Interactive, true, false, recorded.Layout, recorded.Cond), false, func(t *testing.T, p runParts) startedRun {
			e := newSchedEnv(t)
			e.addCandidate("claude")
			sc := e.seed(t, 1, protocol.ScheduleTaskState_PendingCreate, "", "")
			if err := e.store.Update(sc.ID, func(s *Schedule) error { s.Run = recorded; return nil }); err != nil {
				t.Fatal(err)
			}
			sp := &protocol.ScheduleSpec{}
			sp.SetCronPresent(true)
			sp.SetCron([]byte("0 8 * * *"))
			p.onSpec(sp)
			if r := e.edit(t, schedOpConn(e.h).ConnectionID(), sc.ID, sp, ""); r.Status != protocol.ScheduleStatus_Ok {
				t.Fatalf("edit: %v %q", r.Status, r.Message)
			}
			s := e.stored(t, sc.ID)
			return startedRunOf(s.runKind(), s.Run.Record, s.Run.NoPTY, s.Run.Layout, s.Run.Cond)
		}},
		{"issue decide, new task", fresh(time.Hour, time.Hour), false, decide(nil)},
		{"issue decide over a task", fresh(time.Hour, time.Hour), false, decide(func(h *TaskHandler) string {
			return paramsTask(t, h, protocol.TaskKind_Interactive, recorded)
		})},
	} {
		t.Run(path.name, func(t *testing.T) {
			edit := path.name == "schedule edit"
			check := func(what string, p runParts, change func(*startedRun)) {
				t.Helper()
				if path.deadline && p.deadline == nil {
					p.deadline = ptrTo(hourMs)
				}
				want := path.absent
				change(&want)
				if got := path.do(t, p); got != want {
					t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
				}
			}
			layout := func(worktree, inject string) string {
				if edit { // an edit keeps the half it does not name
					if worktree == "-" {
						worktree = "true"
					}
					if inject == "-" {
						inject = "true"
					}
				}
				return "worktree " + worktree + " inject " + inject
			}
			check("nothing named", runParts{}, func(*startedRun) {})
			check("kind oneshot", runParts{kind: ptrTo(protocol.TaskKind_Oneshot)}, func(r *startedRun) { r.Kind, r.NoPTY = protocol.TaskKind_Oneshot, true })
			check("kind oneshot with a pty", runParts{kind: ptrTo(protocol.TaskKind_Oneshot), pty: ptrTo(true)}, func(r *startedRun) { r.Kind = protocol.TaskKind_Oneshot })
			check("size", runParts{size: &[2]uint16{50, 200}}, func(r *startedRun) { r.Cond.Rows, r.Cond.Cols = 50, 200 })
			check("size zero", runParts{size: &[2]uint16{0, 0}}, func(r *startedRun) { r.Cond.Rows, r.Cond.Cols = 0, 0 })
			check("record off", runParts{record: ptrTo(false)}, func(r *startedRun) { r.Record = false })
			check("record on", runParts{record: ptrTo(true)}, func(r *startedRun) { r.Record = true })
			check("no pty", runParts{pty: ptrTo(false)}, func(r *startedRun) { r.NoPTY = true })
			check("pty", runParts{pty: ptrTo(true)}, func(r *startedRun) { r.NoPTY = false })
			check("no worktree", runParts{worktree: ptrTo(false)}, func(r *startedRun) { r.Layout = layout("false", "-") })
			check("no inject", runParts{inject: ptrTo(false)}, func(r *startedRun) { r.Layout = layout("-", "false") })
			check("deadline", runParts{deadline: ptrTo(2 * hourMs)}, func(r *startedRun) { r.Cond.Deadline = 2 * time.Hour })
			check("quiet", runParts{quiet: ptrTo(2 * minuteMs)}, func(r *startedRun) { r.Cond.Quiet = 2 * time.Minute })
			check("quiet zero", runParts{quiet: ptrTo(uint64(0))}, func(r *startedRun) { r.Cond.Quiet = defaultQuiet })
			check("blocked", runParts{blocked: ptrTo(3 * minuteMs)}, func(r *startedRun) { r.Cond.Blocked = 3 * time.Minute })
			check("blocked zero", runParts{blocked: ptrTo(uint64(0))}, func(r *startedRun) { r.Cond.Blocked = defaultBlocked })
			check("queue timeout", runParts{queueMs: ptrTo(4 * minuteMs)}, func(r *startedRun) { r.Cond.QueueTimeout = 4 * time.Minute })
			check("queue timeout zero", runParts{queueMs: ptrTo(uint64(0))}, func(r *startedRun) { r.Cond.QueueTimeout = 0 })
			check("turn end", runParts{turnEnd: ptrTo(protocol.TurnEndSignal_Off)}, func(r *startedRun) { r.Cond.TurnEnd = protocol.TurnEndSignal_Off })
			check("turn end unset", runParts{turnEnd: ptrTo(protocol.TurnEndSignal_Unset)}, func(r *startedRun) { r.Cond.TurnEnd = protocol.TurnEndSignal_Any })
		})
	}
}

// A foreground open that names a background condition is refused, whichever
// one it names.
func TestForegroundOpenRefusesEachCondition(t *testing.T) {
	for name, p := range map[string]runParts{
		"deadline":      {deadline: ptrTo(hourMs)},
		"quiet":         {quiet: ptrTo(minuteMs)},
		"blocked":       {blocked: ptrTo(minuteMs)},
		"queue timeout": {queueMs: ptrTo(minuteMs)},
		"turn end":      {turnEnd: ptrTo(protocol.TurnEndSignal_Off)},
	} {
		h := newTestHandler(t)
		openRunner(t, h)
		req := detachedOpen(0, 0)
		p.onOpen(req)
		if r := openBG(h, req, ""); r.Status != protocol.OpenInteractiveStatus_ConditionsWithoutBackground {
			t.Errorf("%s: %v %q, want conditions_without_background", name, r.Status, r.ErrorMsg)
		}
	}
	h := newTestHandler(t)
	openRunner(t, h)
	if r := openBG(h, detachedOpen(0, 0), ""); r.Status != protocol.OpenInteractiveStatus_Ok {
		t.Errorf("no condition: %v %q, want ok", r.Status, r.ErrorMsg)
	}
}

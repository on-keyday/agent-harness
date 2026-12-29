package server

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/agent-harness/topics"
	"github.com/on-keyday/objtrsf/objproto"
)

// A3 (A-D29): `session new --oneshot`.

func withOneshot(oi *protocol.OpenInteractiveRequest) *protocol.OpenInteractiveRequest {
	oi.Run.PutKind(protocol.TaskKind_Oneshot)
	return oi
}

// oneshotRunner registers a runner on /r whose hello did (or did not) say it
// runs --oneshot, and returns its connection.
func oneshotRunner(h *TaskHandler, name string, serves bool) *fakeConn {
	now := time.Now()
	rc := &fakeConn{id: objproto.MustParseConnectionID(fmt.Sprintf("ws:127.0.0.1:%d-1", 9170+len(name))), nextStreamID: 42, autoSendStreams: true}
	h.Registry.Add(&RunnerEntry{
		ID: tcid(name), Identity: testRunnerID(name), Hostname: "h", AllowedRoots: []string{"/r"}, MaxTasks: 4,
		ActiveTasks: map[string]struct{}{}, ConnectedAt: now, LastTaskActivity: now, Conn: rc,
		AgentProfiles: []string{"claude"}, OneshotSessions: serves,
	})
	return rc
}

func sentOpenExec(t *testing.T, rc *fakeConn) *protocol.OpenExecRunnerRequest {
	t.Helper()
	for _, raw := range rc.sent {
		rr := &protocol.RunnerRequest{}
		if _, err := rr.Decode(raw[1:]); err == nil && rr.Kind == protocol.RunnerRequestType_OpenExec {
			return rr.OpenExec()
		}
	}
	t.Fatal("no OpenExec sent")
	return nil
}

func TestOneshotOpenRelaysBit(t *testing.T) {
	h := newTestHandler(t)
	rc := oneshotRunner(h, "A", true)
	oi := withOneshot(detachedOpen(40, 120))
	oi.SetAgentProfile([]byte("claude"))
	resp, _ := h.handleOpenInteractive(pOf(h, objproto.ConnectionID{}), pOf(h, objproto.ConnectionID{}).Held(), nil, oi, protocol.OperatorOn(protocol.ClientSurface_Cli), "answer this")
	if resp.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("status %v %q", resp.Status, resp.ErrorMsg)
	}
	if oer := sentOpenExec(t, rc); !oer.Oneshot() || !oer.PromptPresent() {
		t.Fatalf("OpenExec oneshot=%v prompt=%v", oer.Oneshot(), oer.PromptPresent())
	}
	if e := taskOf(t, h, resp); e.Kind != protocol.TaskKind_Oneshot {
		t.Fatalf("task kind=%v, want TaskKind_Oneshot", e.Kind)
	}
}

func TestOneshotOpenNeedsPrompt(t *testing.T) {
	h := newTestHandler(t)
	oneshotRunner(h, "A", true)
	fg := withOneshot(detachedOpen(40, 120))
	fg.SetAgentProfile([]byte("claude"))
	if resp, _ := h.handleOpenInteractive(pOf(h, objproto.ConnectionID{}), pOf(h, objproto.ConnectionID{}).Held(), nil, fg, protocol.OperatorOn(protocol.ClientSurface_Cli), ""); resp.Status != protocol.OpenInteractiveStatus_PromptRequired {
		t.Fatalf("foreground without a prompt: %v", resp.Status)
	}
	// A background open already needs one; the rule holds there too.
	if r := openBG(h, withOneshot(bgOpen("claude")), ""); r.Status != protocol.OpenInteractiveStatus_PromptRequired {
		t.Fatalf("background without a prompt: %v", r.Status)
	}
}

// Review Focus 1: a runner that did not say it runs --oneshot would ignore the
// bit and start the interactive argv. It never gets one.
func TestOneshotOpenSkipsRunnersWithoutHelloBit(t *testing.T) {
	h := newTestHandler(t)
	old := oneshotRunner(h, "OL", false)
	fg := withOneshot(detachedOpen(40, 120))
	fg.SetAgentProfile([]byte("claude"))
	resp, _ := h.handleOpenInteractive(pOf(h, objproto.ConnectionID{}), pOf(h, objproto.ConnectionID{}).Held(), nil, fg, protocol.OperatorOn(protocol.ClientSurface_Cli), "p")
	if resp.Status != protocol.OpenInteractiveStatus_ProfileUnavailable {
		t.Fatalf("foreground on an old runner only: %v, want profile_unavailable", resp.Status)
	}
	if len(old.sent) != 0 {
		t.Fatalf("the old runner was sent %d messages", len(old.sent))
	}

	bg := openBG(h, withOneshot(bgOpen("claude")), "p")
	if bg.Status != protocol.OpenInteractiveStatus_Ok || !bg.Queued() {
		t.Fatalf("background: %v queued=%v", bg.Status, bg.Queued())
	}
	id := taskOf(t, h, bg).ID
	var started []string
	s := NewScheduler(h.Registry, h.Tasks, func(_ objproto.ConnectionID, tID string) error { started = append(started, tID); return nil })
	s.Tick()
	if len(started) != 0 {
		t.Fatalf("Tick placed a --oneshot task on a runner without the bit: %v", started)
	}
	if w := h.waitReasonFor(operatorRunnerView(h), taskOf(t, h, bg)); w != protocol.WaitReason_NoCandidate {
		t.Fatalf("wait reason %v, want no_candidate", w)
	}
	oneshotRunner(h, "NEW", true)
	s.Tick()
	if len(started) != 1 || started[0] != id {
		t.Fatalf("after a runner with the bit connected, started %v", started)
	}
}

func TestRunnerEntryRecordsOneshotSessionsFromHello(t *testing.T) {
	var hello protocol.RunnerHello
	hello.SetOneshotSessions(true)
	if e := runnerEntryFromHello(tcid("R"), hello, 1, time.Now()); !e.OneshotSessions {
		t.Fatal("RunnerEntry.OneshotSessions not set from the hello")
	}
}

// A queued --oneshot task keeps the flag across a restart, so Tick still
// starts it with the oneshot argv.
func TestOneshotFlagSurvivesReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	w, err := OpenWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	store := NewTaskStore()
	store.SetWAL(w)
	id, err := store.CreateWithinLimits(gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), "/r", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{}, "claude",
		RunSpec{Mode: protocol.RunMode_Background, Cond: RunConditions{Deadline: time.Hour}})
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	events, _, err := ReadWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	r := NewTaskStore()
	r.ReplayEvents(events)
	if e, _ := r.Get(id); e.Kind != protocol.TaskKind_Oneshot {
		t.Fatalf("oneshot kind lost across replay: %v", e.Kind)
	}

	// Legacy A3 WAL entries wrote kind=interactive + oneshot=true; replay
	// upgrades them to TaskKind_Oneshot.
	legacyID := "0123456789abcdef0123456789abcdef"
	legacy := NewTaskStore()
	legacy.ReplayEvents([]WALEvent{{
		Type:     "task_created",
		TaskID:   legacyID,
		RepoPath: "/r",
		Prompt:   "p",
		Kind:     uint8(protocol.TaskKind_Interactive),
		RunMode:  uint8(protocol.RunMode_Background),
		Oneshot:  true,
	}})
	if e, ok := legacy.Get(legacyID); !ok || e.Kind != protocol.TaskKind_Oneshot {
		t.Fatalf("legacy A3 WAL replay: ok=%v kind=%v, want TaskKind_Oneshot", ok, e.Kind)
	}
}

// List carries TaskKind_Oneshot on the row's kind field.
func TestListCarriesOneshot(t *testing.T) {
	h := newTestHandler(t)
	mk := func(kind protocol.TaskKind) string {
		id, err := h.Tasks.CreateWithinLimits(gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), "/r", "p", kind, protocol.OperatorOn(protocol.ClientSurface_Cli),
			protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "claude",
			RunSpec{Mode: protocol.RunMode_Foreground})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	oneID, plainID := mk(protocol.TaskKind_Oneshot), mk(protocol.TaskKind_Interactive)

	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(defaultListQuery())
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9830-1"), nextSendStreamID: 10}
	recordOperator(h, conn.ConnectionID())
	h.Handle(conn, encodeTaskControlRequest(t, req))
	if len(conn.sendStreams) != 1 {
		t.Fatalf("list: %d send streams", len(conn.sendStreams))
	}
	got := map[string]protocol.TaskKind{}
	for _, ti := range decodeListBody(t, conn.sendStreams[0].bytes).Tasks {
		got[fmt.Sprintf("%x", ti.Id.Id[:])] = ti.Kind
	}
	if v, ok := got[oneID]; !ok || v != protocol.TaskKind_Oneshot {
		t.Errorf("--oneshot task: listed=%v kind=%v, want oneshot", ok, v)
	}
	if v, ok := got[plainID]; !ok || v != protocol.TaskKind_Interactive {
		t.Errorf("plain session: listed=%v kind=%v, want interactive", ok, v)
	}
}

// The task event carries TaskKind_Oneshot too, so the TUI updates a known row
// from events alone.
func TestTaskEventCarriesOneshot(t *testing.T) {
	s := New(Config{})
	getEvents := captureTaskEvents(s, topics.TasksStatus())
	oneID, err := s.tasks.CreateWithinLimits(gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), "/repo", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "claude",
		RunSpec{Mode: protocol.RunMode_Foreground})
	if err != nil {
		t.Fatal(err)
	}
	plainID := detachedTask(t, s)
	for _, id := range []string{oneID, plainID} {
		s.tasks.Assign(id, testRunnerID("ws:127.0.0.1:8539-40"), RunnerHost{}, "", nil, false)
		_ = s.tasks.SetDetached(id)
		s.tasks.MarkFailed(id, "runner_disconnected")
	}
	ended := map[string]protocol.TaskKind{}
	for _, ev := range getEvents() {
		if ev.Kind == protocol.StatusEventKind_TaskEnded {
			ended[fmt.Sprintf("%x", ev.TaskId.Id[:])] = ev.TaskKind
		}
	}
	if v, ok := ended[oneID]; !ok || v != protocol.TaskKind_Oneshot {
		t.Errorf("--oneshot task's event: seen=%v kind=%v, want oneshot", ok, v)
	}
	if v, ok := ended[plainID]; !ok || v != protocol.TaskKind_Interactive {
		t.Errorf("plain task's event: seen=%v kind=%v, want interactive", ok, v)
	}
}

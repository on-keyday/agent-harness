package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// Records written before 2026-12-26 hold one number, which for the operator
// named the program. They must keep reading as that, and as the operator.
func TestStoredCallerReadsOldRecords(t *testing.T) {
	for old, want := range map[uint8]protocol.Caller{
		0: {},
		1: protocol.OperatorOn(protocol.ClientSurface_Cli),
		2: protocol.OperatorOn(protocol.ClientSurface_Tui),
		3: protocol.OperatorOn(protocol.ClientSurface_Webui),
		4: protocol.CallerOf(protocol.CallerKind_Agent),
		6: protocol.CallerOf(protocol.CallerKind_Schedule),
		7: protocol.CallerOf(protocol.CallerKind_Credential),
		8: protocol.CallerOf(protocol.CallerKind_Issue),
	} {
		if got := storedCaller(old, 0); got != want {
			t.Errorf("old %d = %+v, want %+v", old, got, want)
		}
	}
	for _, c := range []protocol.Caller{
		protocol.OperatorOn(protocol.ClientSurface_Webui), protocol.OperatorOn(protocol.ClientSurface_Unspecified),
		{Kind: protocol.CallerKind_Agent, Surface: protocol.ClientSurface_Cli},
		{Kind: protocol.CallerKind_Credential, Surface: protocol.ClientSurface_Webui},
	} {
		if got := storedCaller(uint8(c.Kind), uint8(c.Surface)); got != c {
			t.Errorf("%+v read back as %+v", c, got)
		}
	}
}

func TestOldWALRecordKeepsItsCaller(t *testing.T) {
	const id = "aa112233445566778899aabbccddeeff"
	var evs []WALEvent
	for _, line := range []string{
		`{"type":"task_created","task_id":"` + id + `","repo_path":"/r","origin_kind":3}`,
		`{"type":"task_resumed","task_id":"` + id + `","resumed_by_kind":7}`,
	} {
		var ev WALEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		evs = append(evs, ev)
	}
	s := NewTaskStore()
	s.ReplayEvents(evs)
	got, ok := s.Get(id)
	if !ok {
		t.Fatal("task lost")
	}
	if got.Origin.Label() != "webui" || got.ResumedBy.Label() != "credential" {
		t.Fatalf("origin %q resumed_by %q, want webui and credential", got.Origin.Label(), got.ResumedBy.Label())
	}
}

// Who and which program both survive the WAL.
func TestCallerSurvivesTheWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.log")
	wal, err := OpenWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewTaskStore()
	s.SetWAL(wal)
	origin := protocol.Caller{Kind: protocol.CallerKind_Credential, Surface: protocol.ClientSurface_Webui}
	resumer := protocol.Caller{Kind: protocol.CallerKind_Agent, Surface: protocol.ClientSurface_Cli}
	id := s.Create("/r", "p", protocol.TaskKind_Oneshot, origin, protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{}, "")
	s.Assign(id, testRunnerID("x"), RunnerHost{}, "/wt", nil, false)
	s.Finish(id, 0, nil)
	if _, err := s.Resume(gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0)), gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), id, "p2", nil, protocol.RunnerSelector{}, "", resumer, GrantUpdate{}, protocol.TaskKind_Oneshot, "", protocol.TaskID{}, false, RunSpec{}); err != nil {
		t.Fatal(err)
	}
	wal.Close() //nolint:errcheck
	evs, _, err := ReadWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	s2 := NewTaskStore()
	s2.ReplayEvents(evs)
	if got, _ := s2.Get(id); got.Origin != origin || got.ResumedBy != resumer {
		t.Fatalf("origin %+v resumed_by %+v after replay", got.Origin, got.ResumedBy)
	}
}

// The issue file, written by this server, then the same file as one from
// before the surface was a field of its own.
func TestIssueFileKeepsItsCallers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "issues.json")
	st, err := LoadIssueStore(path)
	if err != nil {
		t.Fatal(err)
	}
	agent := protocol.Caller{Kind: protocol.CallerKind_Agent, Surface: protocol.ClientSurface_Cli}
	op := protocol.OperatorOn(protocol.ClientSurface_Webui)
	i := testIssue("t", "")
	i.Proposals = []IssueProposal{{Text: "x", ByCaller: agent}}
	i.Decision = &IssueDecision{ByCaller: op, At: i.CreatedAt}
	i.History = []IssueHistoryEntry{{Kind: protocol.IssueHistoryKind_Decided, At: i.CreatedAt, ByCaller: op}}
	added, err := st.Add(i)
	if err != nil {
		t.Fatal(err)
	}
	check := func(what string, wantAgent protocol.Caller) {
		t.Helper()
		st, err := LoadIssueStore(path)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		got, _ := st.Get(added.ID)
		if got.Proposals[0].ByCaller != wantAgent || got.Decision.ByCaller != op || got.History[0].ByCaller != op {
			t.Errorf("%s: proposal %+v decision %+v history %+v", what, got.Proposals[0].ByCaller, got.Decision.ByCaller, got.History[0].ByCaller)
		}
	}
	check("new file", agent)

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, `"by_surface"`) {
			continue
		}
		kept = append(kept, strings.Replace(line, `"by_kind": 9`, `"by_kind": 3`, 1))
	}
	old := strings.Join(kept, "\n")
	if strings.Count(old, `"by_kind": 3`) != 2 {
		t.Fatalf("the old file was not made:\n%s", old)
	}
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	check("old file", protocol.CallerOf(protocol.CallerKind_Agent))
}

func TestScheduleFileKeepsItsCallers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "schedules.json")
	st, err := LoadScheduleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	cred := protocol.Caller{Kind: protocol.CallerKind_Credential, Surface: protocol.ClientSurface_Webui}
	a := fullSchedule(t, scheduleID(1), 0)
	a.EditedByCaller = cred
	if err := st.Put(a); err != nil {
		t.Fatal(err)
	}
	st2, err := LoadScheduleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st2.Get(a.ID); got.EditedByCaller != cred {
		t.Fatalf("edited by %+v after reload, want %+v", got.EditedByCaller, cred)
	}
}

// A page asks for everything it shows, so a credential opening one is refused
// once per screen. Those refusals are not requests: the same credential's
// refusals on the CLI, and an agent's, are.
func TestWebUIRefusalsOfACredentialAreNotRequests(t *testing.T) {
	refuse := func(t *testing.T, surface protocol.ClientSurface, kind protocol.CallerKind) (recorded protocol.Capability, entries int) {
		h := newTestHandler(t)
		h.CapsRequests = NewCapsRequestStore()
		id := h.Tasks.Create("repo", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
			protocol.RunnerSelector{}, nil, authority.Grant{}, "")
		conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9704-1")}
		h.recordCaller(conn.id, protocol.Caller{Kind: kind, Surface: surface})
		h.recordIdentity(conn.id, h.connGenOf(conn.id), gate.TaskIdentity(hexToTaskID(t, id), [32]byte{}))
		// Through the gate, as a page's snapshot is refused.
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_HostLog, RequestId: 1}}
		req.SetHostLog(protocol.HostLogRequest{})
		h.Handle(conn, encodeTaskControlRequest(t, req))
		resp := lastTaskControlResponse(t, conn)
		pd := resp.PermissionDenied()
		if pd == nil {
			t.Fatalf("%v, want permission_denied", resp.Kind)
		}
		// And from inside a handler.
		h.denyTaskControl(conn, protocol.TaskControlKind_ScheduleRun, 2, protocol.Capability_Resume)
		return pd.RecordedCap, len(h.CapsRequests.List())
	}
	if rec, n := refuse(t, protocol.ClientSurface_Webui, protocol.CallerKind_Credential); rec != 0 || n != 0 {
		t.Errorf("credential on the webui: recorded_cap %v, %d entries, want none", rec, n)
	}
	for _, c := range []protocol.Caller{
		{Kind: protocol.CallerKind_Credential, Surface: protocol.ClientSurface_Cli},
		{Kind: protocol.CallerKind_Agent, Surface: protocol.ClientSurface_Cli},
	} {
		if rec, n := refuse(t, c.Surface, c.Kind); rec != protocol.Capability_HostLog || n != 2 {
			t.Errorf("%s: recorded_cap %v, %d entries, want host_log and 2", c.Label(), rec, n)
		}
	}
}

package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// The server's own maintenance operations (maintenance-operations spec §4.2,
// §4.4, §4.6).

type spawnCall struct {
	argv          []string
	logPath, unit string
}

// serverMaintRig is an updateFixture whose server has a data dir and a fake
// spawn: exit, when non-nil, is what the command's wait returns, and the
// spawn records each call.
type serverMaintRig struct {
	*updateFixture
	dir   string
	mu    sync.Mutex
	calls []spawnCall
	exit  chan int
}

func newServerMaintRig(t *testing.T, rev string) *serverMaintRig {
	t.Helper()
	r := &serverMaintRig{updateFixture: newUpdateFixture(t), dir: t.TempDir(), exit: make(chan int, 4)}
	sm := newServerMaint(r.dir, rev, time.Now())
	sm.spawn = func(argv []string, logPath, unit string) (func() (int, error), error) {
		r.mu.Lock()
		r.calls = append(r.calls, spawnCall{argv, logPath, unit})
		r.mu.Unlock()
		return func() (int, error) { return <-r.exit, nil }, nil
	}
	r.h.ServerMaint = sm
	return r
}

func (r *serverMaintRig) config(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, "maintenance.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// maintPython is an absolute argv[0]: on Windows a path needs its drive.
var maintPython = map[bool]string{false: "/usr/bin/python3", true: "C:/python3.exe"}[runtime.GOOS == "windows"]

var serverOps = `{"maintenance":[
	{"name":"update","argv":["` + maintPython + `","/abs/server.py","update"]},
	{"name":"logs","restarts":false,"argv":["` + maintPython + `","rotate"]}]}`

func (r *serverMaintRig) maint(t *testing.T, name string, force bool) (protocol.MaintStatus, *protocol.ServerMaintBody) {
	t.Helper()
	return r.maintOn(t, keyVerbConn(r.h), name, force)
}

func (r *serverMaintRig) maintOn(t *testing.T, conn *fakeConn, name string, force bool) (protocol.MaintStatus, *protocol.ServerMaintBody) {
	t.Helper()
	sr := protocol.ServerMaintRequest{}
	sr.Name.SetName([]byte(name))
	sr.SetForce(force)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ServerMaint, RequestId: 11}}
	req.SetServerMaint(sr)
	r.h.Handle(conn, encodeTaskControlRequest(t, req))
	var resp protocol.TaskControlResponse
	eventually(t, "a server_maint answer", func() bool {
		conn.sentMu.Lock()
		n := len(conn.sent)
		conn.sentMu.Unlock()
		if n == 0 {
			return false
		}
		resp = lastTaskControlResponse(t, conn)
		return resp.ServerMaint() != nil
	})
	m := resp.ServerMaint()
	if m.StreamId == 0 {
		return m.Status, nil
	}
	var body protocol.ServerMaintBody
	if err := body.DecodeExact(conn.sendStreamBytes(t, m.StreamId)); err != nil {
		t.Fatal(err)
	}
	return m.Status, &body
}

func (r *serverMaintRig) record(t *testing.T, name string) protocol.MaintenanceRecord {
	t.Helper()
	for _, rec := range r.h.ServerMaint.info().Records {
		if string(rec.Name.Name) == name {
			return rec
		}
	}
	t.Fatalf("no record of %s", name)
	return protocol.MaintenanceRecord{}
}

func TestServerMaintNotConfiguredAndUnknown(t *testing.T) {
	r := newServerMaintRig(t, "rev1")
	if st, _ := r.maint(t, "update", false); st != protocol.MaintStatus_NotConfigured {
		t.Fatalf("no file: %v", st)
	}
	r.config(t, `{"maintenance":[{"name":"Bad","argv":["/x"]}]}`)
	st, body := r.maint(t, "update", false)
	if st != protocol.MaintStatus_NotConfigured || body == nil || !strings.Contains(string(body.Error), "name") {
		t.Fatalf("broken file: %v %+v", st, body)
	}
	r.config(t, serverOps)
	st, body = r.maint(t, "nope", false)
	if st != protocol.MaintStatus_UnknownOperation || body == nil || !reflect.DeepEqual(offeredNames(body.Offered), []string{"logs", "update"}) {
		t.Fatalf("unknown: %v %+v", st, body)
	}
	if len(r.calls) != 0 {
		t.Fatal("a refusal spawned")
	}
}

func TestServerMaintRestartingInUseAndForce(t *testing.T) {
	r := newServerMaintRig(t, "rev1")
	r.config(t, serverOps)
	r.add(t, "ws:127.0.0.1:9900-1", "lab", r.newKey(t, "lab"), nil, "00112233445566778899aabbccddeeff")
	st, body := r.maint(t, "update", false)
	if st != protocol.MaintStatus_InUse || body == nil || len(body.Tasks) != 1 {
		t.Fatalf("in_use: %v %+v", st, body)
	}
	if st, _ := r.maint(t, "update", true); st != protocol.MaintStatus_Started {
		t.Fatalf("forced: %v", st)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) != 1 || !reflect.DeepEqual(r.calls[0].argv, []string{maintPython, "/abs/server.py", "update"}) {
		t.Fatalf("spawned %+v", r.calls)
	}
}

func TestServerMaintNoRestartSkipsTaskCheck(t *testing.T) {
	r := newServerMaintRig(t, "rev1")
	r.config(t, serverOps)
	r.add(t, "ws:127.0.0.1:9910-1", "lab", r.newKey(t, "lab"), nil, "00112233445566778899aabbccddeeff")
	if st, _ := r.maint(t, "logs", false); st != protocol.MaintStatus_Started {
		t.Fatalf("a non-restarting operation with a live task: %v", st)
	}
}

func TestServerMaintLock(t *testing.T) {
	r := newServerMaintRig(t, "rev1")
	r.config(t, serverOps)
	if st, _ := r.maint(t, "logs", false); st != protocol.MaintStatus_Started {
		t.Fatalf("first: %v", st)
	}
	if st, _ := r.maint(t, "update", true); st != protocol.MaintStatus_AlreadyRunning {
		t.Fatalf("second while the first runs: %v", st)
	}
	r.exit <- 0
	eventually(t, "the lock released", func() bool {
		return r.h.ServerMaint.info().Records[0].Command == protocol.UpdateCommandState_Exited
	})
	if st, _ := r.maint(t, "update", true); st != protocol.MaintStatus_Started {
		t.Fatalf("after the first exited: %v", st)
	}
}

func TestServerMaintRecordWrittenAtEachChange(t *testing.T) {
	r := newServerMaintRig(t, "rev1")
	r.config(t, serverOps)
	path := filepath.Join(r.dir, "maintenance-last.json")
	if st, _ := r.maint(t, "logs", false); st != protocol.MaintStatus_Started {
		t.Fatalf("start: %v", st)
	}
	read := func() []serverMaintRecord {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var f serverMaintFile
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		return f.Records
	}
	if recs := read(); len(recs) != 1 || recs[0].Command != "pending" || recs[0].PrevRev != "rev1" {
		t.Fatalf("at start %+v", recs)
	}
	if st, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Fatalf("mode %v %v", st.Mode(), err)
	}
	r.exit <- 4
	eventually(t, "the exit written", func() bool {
		recs := read()
		return len(recs) == 1 && recs[0].Command == "exited" && recs[0].ExitCode == 4
	})
	if c := r.calls[0]; c.logPath != filepath.Join(r.dir, "maintenance", "logs.log") || !strings.HasPrefix(c.unit, "harness-server-maint-logs-") {
		t.Fatalf("spawn %+v", c)
	}
}

// writeRecords puts a record file in place as an old server left it.
func writeRecords(t *testing.T, dir string, recs ...serverMaintRecord) {
	t.Helper()
	b, _ := json.Marshal(serverMaintFile{Records: recs})
	if err := os.WriteFile(filepath.Join(dir, "maintenance-last.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The new server reads what the old one left (spec §4.6): a restarting run
// under 30 minutes old came back on this build, its exit unseen and still
// pending; an older one is left alone; a non-restarting one that never
// reported is lost.
func TestServerMaintStartupReconcile(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	ms := func(d time.Duration) uint64 { return uint64(now.Add(-d).UnixMilli()) }
	writeRecords(t, dir,
		serverMaintRecord{Name: "update", Restarts: true, StartedMs: ms(time.Minute), Command: "pending", Returned: "waiting", PrevRev: "rev1"},
		serverMaintRecord{Name: "same", Restarts: true, StartedMs: ms(time.Minute), Command: "pending", Returned: "waiting", PrevRev: "rev2"},
		serverMaintRecord{Name: "old", Restarts: true, StartedMs: ms(time.Hour), Command: "pending", Returned: "waiting", PrevRev: "rev1"},
		serverMaintRecord{Name: "logs", Restarts: false, StartedMs: ms(time.Minute), Command: "pending", Returned: "waiting"},
	)
	sm := newServerMaint(dir, "rev2", now)
	got := map[string]protocol.MaintenanceRecord{}
	for _, rec := range sm.info().Records {
		got[string(rec.Name.Name)] = rec
	}
	if u := got["update"]; u.Returned != protocol.UpdateReturnState_Back || string(u.Rev) != "rev2" || u.SameBuild() || u.Command != protocol.UpdateCommandState_Pending {
		t.Fatalf("update %+v", u)
	}
	if s := got["same"]; s.Returned != protocol.UpdateReturnState_Back || !s.SameBuild() {
		t.Fatalf("same %+v", s)
	}
	// Older than 30 minutes: never credited as back; it ends as not back
	// rather than reading "not back yet" forever (review finding).
	if o := got["old"]; o.Returned != protocol.UpdateReturnState_NotBack {
		t.Fatalf("a run older than 30 minutes: %+v", o)
	}
	if l := got["logs"]; l.Command != protocol.UpdateCommandState_Lost {
		t.Fatalf("logs %+v", l)
	}
	// And what it decided is on disk.
	b, _ := os.ReadFile(filepath.Join(dir, "maintenance-last.json"))
	if !strings.Contains(string(b), `"back"`) || !strings.Contains(string(b), `"lost"`) {
		t.Fatalf("reconcile not written: %s", b)
	}
}

func TestServerMaintConfigReadEachTime(t *testing.T) {
	r := newServerMaintRig(t, "rev1")
	r.config(t, `{"maintenance":[{"name":"a","restarts":false,"argv":["`+maintPython+`"]}]}`)
	if st, _ := r.maint(t, "b", false); st != protocol.MaintStatus_UnknownOperation {
		t.Fatalf("before the edit: %v", st)
	}
	r.config(t, `{"maintenance":[{"name":"b","restarts":false,"argv":["`+maintPython+`"]}]}`)
	if st, _ := r.maint(t, "b", false); st != protocol.MaintStatus_Started {
		t.Fatalf("after the edit: %v", st)
	}
}

func TestServerMaintRecordFileUnreadable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "maintenance-last.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	sm := newServerMaint(dir, "rev1", time.Now())
	if recs := sm.info().Records; len(recs) != 0 {
		t.Fatalf("records from a broken file: %+v", recs)
	}
}

func TestListCarriesServerMaintenance(t *testing.T) {
	r := newServerMaintRig(t, "rev1")
	r.config(t, serverOps)
	info := r.h.ServerMaint.info()
	if !reflect.DeepEqual(offeredNames(info.Ops), []string{"logs", "update"}) || info.ErrorPresent() {
		t.Fatalf("info %+v", info)
	}
	r.config(t, `{"maintenance":`)
	if info := r.h.ServerMaint.info(); !info.ErrorPresent() || len(info.Ops) != 0 {
		t.Fatalf("a broken file: %+v", info)
	}
}

// The server's operations go with the runners: to the same callers
// (runner_view), not to one without it; and not at all without a data dir.
func TestListGatesServerMaintenanceWithTheRunners(t *testing.T) {
	h := newTestHandler(t)
	aHex := h.Tasks.Create("r", "A", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: authority.Scope{}},
		"")
	aTID := hexToTaskID(t, aHex)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(defaultListQuery())
	port := 0
	listAs := func(asOperator bool) protocol.ListResultBody {
		t.Helper()
		port++
		c := &fakeConn{id: objproto.MustParseConnectionID(fmt.Sprintf("ws:127.0.0.1:%d-1", 9960+port)), nextSendStreamID: 10}
		if asOperator {
			recordOperator(h, c.ConnectionID())
		} else {
			h.recordIdentity(c.ConnectionID(), h.connGenOf(c.ConnectionID()), gate.TaskIdentity(aTID, [32]byte{}))
		}
		h.Handle(c, encodeTaskControlRequest(t, req))
		if len(c.sendStreams) != 1 {
			t.Fatalf("expected 1 send stream, got %d", len(c.sendStreams))
		}
		return decodeListBody(t, c.sendStreams[0].bytes)
	}
	if b := listAs(true); b.ServerMaintenancePresent() {
		t.Fatal("a server without a data dir listed maintenance")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "maintenance.json"), []byte(serverOps), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ServerMaint = newServerMaint(dir, "rev1", time.Now())
	b := listAs(true)
	if !b.ServerMaintenancePresent() || b.ServerMaintenance() == nil || len(b.ServerMaintenance().Ops) != 2 {
		t.Fatalf("operator: %v %+v", b.ServerMaintenancePresent(), b.ServerMaintenance())
	}
	if b := listAs(false); b.ServerMaintenancePresent() {
		t.Fatal("no runner_view: the server's maintenance listed")
	}
	h.Tasks.mu.Lock()
	h.Tasks.tasks[aHex].Capabilities |= protocol.Capability_RunnerView
	h.Tasks.mu.Unlock()
	if b := listAs(false); !b.ServerMaintenancePresent() {
		t.Fatal("runner_view: the server's maintenance withheld")
	}
}

// A caller holding server_maint that cannot see a live task is still refused
// in_use (the restart pauses it), but is not shown its id.
func TestServerMaintListsOnlyTasksTheCallerSees(t *testing.T) {
	r := newServerMaintRig(t, "rev1")
	r.config(t, serverOps)
	r.add(t, "ws:127.0.0.1:9990-1", "lab", r.newKey(t, "lab"), nil, "00112233445566778899aabbccddeeff")
	aHex := r.h.Tasks.Create("r", "A", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil,
		authority.Grant{Caps: protocol.Capability_ServerMaint, Scope: authority.Scope{}}, "")
	c := &fakeConn{id: tcid("ws:127.0.0.1:9991-1"), autoSendStreams: true}
	r.h.recordIdentity(c.ConnectionID(), r.h.connGenOf(c.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, aHex), [32]byte{}))
	st, body := r.maintOn(t, c, "update", false)
	if st != protocol.MaintStatus_InUse || body == nil || len(body.Tasks) != 0 {
		t.Fatalf("a task's in_use: %v %+v, want refused with no id shown", st, body)
	}
	// The control: the operator sees the id.
	if st, body := r.maint(t, "update", false); st != protocol.MaintStatus_InUse || body == nil || len(body.Tasks) != 1 {
		t.Fatalf("operator: %v %+v", st, body)
	}
}

// Review finding: the lock is the run, not its name. A restarting `update`
// that exited without restarting leaves its 30-minute timer armed; when it
// fires during a second `update`, it must not release the second one's lock.
func TestServerMaintStaleTimerKeepsALaterRunsLock(t *testing.T) {
	r := newServerMaintRig(t, "rev1")
	r.config(t, serverOps)
	r.h.ServerMaint.window = 150 * time.Millisecond
	if st, _ := r.maint(t, "update", true); st != protocol.MaintStatus_Started {
		t.Fatalf("first: %v", st)
	}
	r.exit <- 1 // the build failed: no restart
	eventually(t, "the first exited", func() bool {
		return r.record(t, "update").Command == protocol.UpdateCommandState_Exited
	})
	r.h.ServerMaint.window = time.Hour // the second run's own window does not end in the test
	if st, _ := r.maint(t, "update", true); st != protocol.MaintStatus_Started {
		t.Fatalf("second: %v", st)
	}
	time.Sleep(300 * time.Millisecond) // the first run's timer fires; the second still runs
	if st, _ := r.maint(t, "logs", false); st != protocol.MaintStatus_AlreadyRunning {
		t.Fatalf("a third while the second runs: %v, want already_running", st)
	}
}

// Review finding: an old restarting record the next server cannot credit
// (started over 30 minutes ago) ends as not back, not "not back yet" forever.
func TestServerMaintOldRestartingRecordEnds(t *testing.T) {
	dir := t.TempDir()
	writeRecords(t, dir, serverMaintRecord{Name: "update", Restarts: true,
		StartedMs: uint64(time.Now().Add(-time.Hour).UnixMilli()), Command: "pending", Returned: "waiting", PrevRev: "r"})
	sm := newServerMaint(dir, "r2", time.Now())
	if rec := sm.info().Records[0]; rec.Returned != protocol.UpdateReturnState_NotBack {
		t.Fatalf("%+v", rec)
	}
}

// Review finding: the data dir's path stays out of what a caller reads.
func TestServerMaintErrorsNameNoPath(t *testing.T) {
	r := newServerMaintRig(t, "rev1")
	if _, body := r.maint(t, "update", false); body == nil || strings.Contains(string(body.Error), r.dir) {
		t.Fatalf("not_configured names the data dir: %+v", body)
	}
	if err := os.Mkdir(filepath.Join(r.dir, "maintenance.json"), 0o700); err != nil { // reads fail, not ENOENT
		t.Fatal(err)
	}
	info := r.h.ServerMaint.info()
	if !info.ErrorPresent() || strings.Contains(string(*info.Error()), r.dir) {
		t.Fatalf("maintenance_error names the data dir: %q", *info.Error())
	}
}

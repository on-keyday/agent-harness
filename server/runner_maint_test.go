package server

import (
	"crypto/ed25519"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Maintenance operations of a runner's machine, the server's half
// (docs/superpowers/specs/2026-12-19-maintenance-operations-design.md §4.4).

// addMaint registers a runner of key that answers run_maintenance and
// advertises entries.
func (f *updateFixture) addMaint(t *testing.T, cid, identity string, key ed25519.PublicKey, entries []MaintTarget, tasks ...string) RunnerEntry {
	t.Helper()
	e := f.add(t, cid, identity, key, nil, tasks...)
	f.n.reg.mu.Lock()
	f.n.reg.runners[e.ID].RunnerMaintenance = true
	f.n.reg.mu.Unlock()
	got, _ := f.n.reg.SetMaintenanceTargets(e.ID, entries)
	return got
}

func (f *updateFixture) maint(t *testing.T, prefix, name string, force bool) (protocol.MaintStatus, *protocol.RunnerMaintBody) {
	t.Helper()
	return f.maintAs(t, keyVerbConn(f.h), prefix, name, force)
}

// maintAs is maint from conn.
func (f *updateFixture) maintAs(t *testing.T, conn *fakeConn, prefix, name string, force bool) (protocol.MaintStatus, *protocol.RunnerMaintBody) {
	t.Helper()
	conn.sentMu.Lock()
	before := len(conn.sent)
	conn.sentMu.Unlock()
	r := protocol.RunnerMaintRequest{}
	r.SetPrefix([]byte(prefix))
	r.Name.SetName([]byte(name))
	r.SetForce(force)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerMaint, RequestId: 9}}
	req.SetRunnerMaint(r)
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	var resp protocol.TaskControlResponse
	eventually(t, "a runner_maint answer", func() bool {
		conn.sentMu.Lock()
		n := len(conn.sent)
		conn.sentMu.Unlock()
		if n == before {
			return false
		}
		resp = lastTaskControlResponse(t, conn)
		return resp.RunnerMaint() != nil
	})
	m := resp.RunnerMaint()
	if m.StreamId == 0 {
		return m.Status, nil
	}
	var body protocol.RunnerMaintBody
	if err := body.DecodeExact(conn.sendStreamBytes(t, m.StreamId)); err != nil {
		t.Fatal(err)
	}
	return m.Status, &body
}

// runMaintSentTo is the (target, name) of each run_maintenance sent on c.
func runMaintSentTo(c ConnHandle) [][2]string {
	fc := c.(*fakeConn)
	fc.sentMu.Lock()
	defer fc.sentMu.Unlock()
	var out [][2]string
	for _, b := range fc.sent {
		if len(b) == 0 || appwire.AppKind(b[0]) != appwire.AppKind_RunnerControl {
			continue
		}
		var req protocol.RunnerRequest
		if _, err := req.Decode(b[1:]); err == nil && req.Kind == protocol.RunnerRequestType_RunMaintenance {
			rm := req.RunMaintenance()
			out = append(out, [2]string{string(rm.Target.Name), string(rm.Name.Name)})
		}
	}
	return out
}

func offeredNames(ops []protocol.MaintenanceOp) []string {
	var out []string
	for _, o := range ops {
		out = append(out, string(o.Name.Name))
	}
	sort.Strings(out)
	return out
}

var labOps = []MaintTarget{{Target: "lab", Name: "update", Restarts: true}, {Target: "lab", Name: "helpers", Restarts: false}}

func TestRunnerMaintRefusalsPerName(t *testing.T) {
	f := newUpdateFixture(t)
	if st, _ := f.maint(t, "ffffffff", "update", false); st != protocol.MaintStatus_NotFound {
		t.Fatalf("no such runner: %v", st)
	}
	lab := f.add(t, "ws:127.0.0.1:9800-1", "lab", f.newKey(t, "lab"), nil)
	if st, _ := f.maint(t, lab.Identity.Hex(), "update", false); st != protocol.MaintStatus_NoUpdater {
		t.Fatalf("nobody offers it: %v", st)
	}
	up := f.addMaint(t, "ws:127.0.0.1:9801-1", "gmk", f.newKey(t, "gmk"), labOps)
	st, body := f.maint(t, lab.Identity.Hex(), "nope", false)
	if st != protocol.MaintStatus_UnknownOperation || body == nil || !reflect.DeepEqual(offeredNames(body.Offered), []string{"helpers", "update"}) {
		t.Fatalf("unknown_operation: %v %+v", st, body)
	}
	if st, _ := f.maint(t, lab.Identity.Hex(), "helpers", false); st != protocol.MaintStatus_Started {
		t.Fatalf("helpers: %v", st)
	}
	if got := runMaintSentTo(up.Conn); !reflect.DeepEqual(got, [][2]string{{"lab", "helpers"}}) {
		t.Fatalf("sent %q", got)
	}
}

func TestRunnerMaintNoRestartSkipsTaskCheck(t *testing.T) {
	f := newUpdateFixture(t)
	lab := f.add(t, "ws:127.0.0.1:9810-1", "lab", f.newKey(t, "lab"), nil, "00112233445566778899aabbccddeeff")
	f.addMaint(t, "ws:127.0.0.1:9811-1", "gmk", f.newKey(t, "gmk"), labOps)
	if st, _ := f.maint(t, lab.Identity.Hex(), "helpers", false); st != protocol.MaintStatus_Started {
		t.Fatalf("a non-restarting operation with a live task and no force: %v, want started", st)
	}
}

func TestRunnerMaintRestartingInUse(t *testing.T) {
	f := newUpdateFixture(t)
	lab := f.add(t, "ws:127.0.0.1:9820-1", "lab", f.newKey(t, "lab"), nil, "00112233445566778899aabbccddeeff")
	f.addMaint(t, "ws:127.0.0.1:9821-1", "gmk", f.newKey(t, "gmk"), labOps)
	st, body := f.maint(t, lab.Identity.Hex(), "update", false)
	if st != protocol.MaintStatus_InUse || body == nil || len(body.Tasks) != 1 {
		t.Fatalf("in_use: %v %+v", st, body)
	}
	if st, _ := f.maint(t, lab.Identity.Hex(), "update", true); st != protocol.MaintStatus_Started {
		t.Fatalf("forced: %v", st)
	}
}

// A machine's operations come from one roots file (spec D12): two runners
// advertising one key, whatever the names, make it ambiguous for every name.
func TestRunnerMaintOneUpdaterPerMachine(t *testing.T) {
	f := newUpdateFixture(t)
	lab := f.add(t, "ws:127.0.0.1:9830-1", "lab", f.newKey(t, "lab"), nil)
	a := f.addMaint(t, "ws:127.0.0.1:9831-1", "a", f.newKey(t, "a"), []MaintTarget{{Target: "lab", Name: "update", Restarts: true}})
	b := f.addMaint(t, "ws:127.0.0.1:9832-1", "b", f.newKey(t, "b"), []MaintTarget{{Target: "lab", Name: "helpers"}})
	for _, name := range []string{"update", "helpers"} {
		st, body := f.maint(t, lab.Identity.Hex(), name, true)
		if st != protocol.MaintStatus_AmbiguousUpdater || body == nil || len(body.Updaters) != 2 {
			t.Fatalf("%s: %v %+v", name, st, body)
		}
	}
	if len(runMaintSentTo(a.Conn))+len(runMaintSentTo(b.Conn)) != 0 {
		t.Fatal("an ambiguous machine's operation asked a runner")
	}
}

func TestRunnerMaintLockSpansNames(t *testing.T) {
	f := newUpdateFixture(t)
	f.h.UpdateReturnWindow = time.Hour
	lab := f.add(t, "ws:127.0.0.1:9840-1", "lab", f.newKey(t, "lab"), nil)
	up := f.addMaint(t, "ws:127.0.0.1:9841-1", "gmk", f.newKey(t, "gmk"), labOps)
	if st, _ := f.maint(t, lab.Identity.Hex(), "helpers", false); st != protocol.MaintStatus_Started {
		t.Fatalf("helpers: %v", st)
	}
	if st, _ := f.maint(t, lab.Identity.Hex(), "update", true); st != protocol.MaintStatus_AlreadyRunning {
		t.Fatalf("update while helpers runs: %v", st)
	}
	var me protocol.MaintenanceEnded
	me.Target.SetName([]byte("lab"))
	me.Name.SetName([]byte("helpers"))
	f.h.maintEnded(up, me)
	if st, _ := f.maint(t, lab.Identity.Hex(), "update", true); st != protocol.MaintStatus_Started {
		t.Fatalf("after helpers ended: %v", st)
	}
}

// recordOf is the record of name on lab's row as a listing shows it.
func (f *updateFixture) recordOf(t *testing.T, labID RunnerEntry, name string) (protocol.MaintenanceRecord, *protocol.MaintenanceInfo) {
	t.Helper()
	for _, r := range f.h.runnersFor(pOf(f.h, operatorConn(f.h, "9899").ConnectionID()).RunnerView()) {
		if r.Id != labID.Identity || !r.MaintenancePresent() {
			continue
		}
		info := r.Maintenance()
		for _, rec := range info.Records {
			if string(rec.Name.Name) == name {
				return rec, info
			}
		}
		return protocol.MaintenanceRecord{}, info
	}
	return protocol.MaintenanceRecord{}, nil
}

func TestRunnerMaintNonRestartingLostOnDisconnect(t *testing.T) {
	f := newUpdateFixture(t)
	f.h.UpdateReturnWindow = time.Hour
	lab := f.add(t, "ws:127.0.0.1:9850-1", "lab", f.newKey(t, "lab"), nil)
	up := f.addMaint(t, "ws:127.0.0.1:9851-1", "gmk", f.newKey(t, "gmk"), labOps)
	if st, _ := f.maint(t, lab.Identity.Hex(), "helpers", false); st != protocol.MaintStatus_Started {
		t.Fatalf("helpers: %v", st)
	}
	f.n.reg.Remove(up.ID) // a disconnect: the registry drops it, then OnRemove
	f.h.updateRunnerRemoved(up.ID)
	if rec, _ := f.recordOf(t, lab, "helpers"); rec.Command != protocol.UpdateCommandState_Lost {
		t.Fatalf("record %+v, want lost", rec)
	}
	// A restarting one stays pending: its exit is not expected to be seen.
	up = f.addMaint(t, "ws:127.0.0.1:9852-1", "gmk2", f.newKey(t, "gmk2"), labOps)
	if st, _ := f.maint(t, lab.Identity.Hex(), "update", true); st != protocol.MaintStatus_Started {
		t.Fatalf("update: %v", st)
	}
	f.n.reg.Remove(up.ID)
	f.h.updateRunnerRemoved(up.ID)
	if rec, _ := f.recordOf(t, lab, "update"); rec.Command != protocol.UpdateCommandState_Pending {
		t.Fatalf("record %+v, want pending", rec)
	}
}

// A runner from before maintenance operations (run_update only, update_targets)
// offers "update", restarting, and is sent run_update.
func TestOldRunnerOffersUpdateOnly(t *testing.T) {
	f := newUpdateFixture(t)
	lab := f.add(t, "ws:127.0.0.1:9860-1", "lab", f.newKey(t, "lab"), nil)
	old := f.add(t, "ws:127.0.0.1:9861-1", "old", f.newKey(t, "old"), []string{"lab"})
	st, body := f.maint(t, lab.Identity.Hex(), "helpers", false)
	if st != protocol.MaintStatus_UnknownOperation || body == nil || !reflect.DeepEqual(offeredNames(body.Offered), []string{"update"}) {
		t.Fatalf("helpers on an old updater: %v %+v", st, body)
	}
	if st, _ := f.maint(t, lab.Identity.Hex(), "update", false); st != protocol.MaintStatus_Started {
		t.Fatalf("update: %v", st)
	}
	if got := runUpdateSentTo(old.Conn); len(got) != 1 || got[0] != "lab" {
		t.Fatalf("run_update sent %q", got)
	}
	if len(runMaintSentTo(old.Conn)) != 0 {
		t.Fatal("run_maintenance sent to a runner without the feature")
	}
}

func TestRunnersForCarriesMaintenance(t *testing.T) {
	f := newUpdateFixture(t)
	f.h.UpdateReturnWindow = time.Hour
	lab := f.add(t, "ws:127.0.0.1:9870-1", "lab", f.newKey(t, "lab"), nil)
	f.addMaint(t, "ws:127.0.0.1:9871-1", "gmk", f.newKey(t, "gmk"), labOps)
	if st, _ := f.maint(t, lab.Identity.Hex(), "update", false); st != protocol.MaintStatus_Started {
		t.Fatalf("update: %v", st)
	}
	rec, info := f.recordOf(t, lab, "update")
	if info == nil || !info.UpdaterPresent() || !reflect.DeepEqual(offeredNames(info.Ops), []string{"helpers", "update"}) {
		t.Fatalf("maintenance %+v", info)
	}
	if rec.Command != protocol.UpdateCommandState_Pending || !rec.Restarts() {
		t.Fatalf("record %+v", rec)
	}
	// The legacy fields stay filled for "update", for clients from before.
	for _, r := range f.h.runnersFor(pOf(f.h, operatorConn(f.h, "9899").ConnectionID()).RunnerView()) {
		if r.Id == lab.Identity && (!r.UpdaterPresent() || !r.LastUpdatePresent()) {
			t.Fatalf("legacy updater/last_update missing: %v %v", r.UpdaterPresent(), r.LastUpdatePresent())
		}
	}
}

// Review finding: another operation of the machine started while a
// restarting one waits for its return must not drop that watch.
func TestRunnerMaintReturnWatchSurvivesAnotherOperation(t *testing.T) {
	f := newUpdateFixture(t)
	f.h.UpdateReturnWindow = time.Hour
	labKey := f.newKey(t, "lab")
	lab := f.add(t, "ws:127.0.0.1:9880-1", "lab", labKey, nil)
	up := f.addMaint(t, "ws:127.0.0.1:9881-1", "gmk", f.newKey(t, "gmk"), labOps)
	if st, _ := f.maint(t, lab.Identity.Hex(), "update", false); st != protocol.MaintStatus_Started {
		t.Fatalf("update: %v", st)
	}
	var me protocol.MaintenanceEnded
	me.Target.SetName([]byte("lab"))
	me.Name.SetName([]byte("update"))
	f.h.maintEnded(up, me)
	if st, _ := f.maint(t, lab.Identity.Hex(), "helpers", false); st != protocol.MaintStatus_Started {
		t.Fatalf("helpers after update's command ended: %v", st)
	}
	f.n.reg.Remove(lab.ID)
	lab = f.add(t, "ws:127.0.0.1:9882-1", "lab2", labKey, nil)
	f.h.updateRunnerAdded(lab)
	if rec, _ := f.recordOf(t, lab, "update"); rec.Returned != protocol.UpdateReturnState_Back {
		t.Fatalf("update's record after the machine came back: %+v", rec)
	}
}

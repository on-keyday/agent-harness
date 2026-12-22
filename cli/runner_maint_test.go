//go:build !js

package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Maintenance operations, the CLI's half (maintenance-operations plan, Task 7).

func mOp(name string, restarts bool) protocol.MaintenanceOp {
	var op protocol.MaintenanceOp
	op.Name.SetName([]byte(name))
	op.SetRestarts(restarts)
	return op
}

func mRec(name string, restarts bool, cmd protocol.UpdateCommandState, exit int32, ret protocol.UpdateReturnState, rev string, same bool) protocol.MaintenanceRecord {
	var r protocol.MaintenanceRecord
	r.Name.SetName([]byte(name))
	r.SetRestarts(restarts)
	r.StartedMs = uint64(time.Date(2026, 12, 19, 6, 50, 0, 0, time.Local).UnixMilli())
	r.Command, r.ExitCode, r.Returned = cmd, exit, ret
	r.SetRev([]byte(rev))
	r.SetSameBuild(same)
	return r
}

func TestMaintRecordStr(t *testing.T) {
	P, E, L := protocol.UpdateCommandState_Pending, protocol.UpdateCommandState_Exited, protocol.UpdateCommandState_Lost
	W, B, N := protocol.UpdateReturnState_Waiting, protocol.UpdateReturnState_Back, protocol.UpdateReturnState_NotBack
	for _, tc := range []struct {
		rec    protocol.MaintenanceRecord
		server bool
		want   string
	}{
		{mRec("helpers", false, P, 0, W, "", false), false, "12-19 06:50 running"},
		{mRec("helpers", false, E, 2, W, "", false), false, "12-19 06:50 exit 2"},
		{mRec("helpers", false, L, 0, W, "", false), false, "12-19 06:50 lost (the updater went away before it ended)"},
		{mRec("helpers", false, L, 0, W, "", false), true, "12-19 06:50 lost (the server restarted before it ended)"},
		{mRec("update", true, P, 0, W, "", false), false, "12-19 06:50 running, not back yet"},
		{mRec("update", true, E, 0, B, "0123456789ab", false), false, "12-19 06:50 exit 0, back on 01234567"},
		// A restarting operation whose daemon came back before its exit was
		// seen: normal, not lost (spec §4.6).
		{mRec("update", true, P, 0, B, "0123456789ab", true), true, "12-19 06:50 restarted before it exited, back on 01234567 (the same build)"},
		{mRec("update", true, E, 3, N, "", false), false, "12-19 06:50 exit 3, not back after 30m"},
		{mRec("update", true, E, 3, N, "", false), true, "12-19 06:50 exit 3, not restarted"},
		{mRec("update", true, protocol.UpdateCommandState_NotConfigured, 0, W, "", false), false, "12-19 06:50 not configured on the updater, not back yet"},
	} {
		if got := MaintRecordStr(tc.rec, tc.server); got != tc.want {
			t.Errorf("got %q\nwant %q", got, tc.want)
		}
	}
}

func runnerWithMaint(host string, ops []protocol.MaintenanceOp, recs ...protocol.MaintenanceRecord) protocol.RunnerInfo {
	var r protocol.RunnerInfo
	r.SetHostname([]byte("lab"))
	if host == "" && len(recs) == 0 {
		return r
	}
	var info protocol.MaintenanceInfo
	if host != "" {
		info.SetUpdaterPresent(true)
		var u protocol.RunnerKeyUser
		u.SetHostname([]byte(host))
		info.SetUpdater(u)
		info.SetOps(ops)
	}
	info.SetRecords(recs)
	r.SetMaintenancePresent(true)
	r.SetMaintenance(info)
	return r
}

func TestListRunnerRowPrintsMaint(t *testing.T) {
	ops := []protocol.MaintenanceOp{mOp("update", true), mOp("helpers", false)}
	rec := mRec("helpers", false, protocol.UpdateCommandState_Exited, 0, protocol.UpdateReturnState_Waiting, "", false)
	for _, tc := range []struct {
		r    protocol.RunnerInfo
		want []string
		not  []string
	}{
		{runnerWithMaint("gmk", ops, rec), []string{"maint=update,helpers@gmk", `last_helpers="12-19 06:50 exit 0"`}, []string{"update=", "last_update="}},
		{runnerWithMaint("", nil), []string{"maint=none"}, []string{"last_"}},
	} {
		lr := &protocol.ListResultBody{Runners: []protocol.RunnerInfo{tc.r}}
		lr.RunnersLen = 1
		var flat, tree strings.Builder
		renderList(lr, listWanted{}, &flat)
		renderListTree(lr, listWanted{}, &tree)
		for _, out := range []string{flat.String(), tree.String()} {
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("want %q in:\n%s", w, out)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(out, n) {
					t.Errorf("want no %q in:\n%s", n, out)
				}
			}
		}
	}
}

func TestListServerLinePrintsMaint(t *testing.T) {
	lr := &protocol.ListResultBody{}
	var info protocol.MaintenanceInfo
	info.SetOps([]protocol.MaintenanceOp{mOp("update", true)})
	info.SetRecords([]protocol.MaintenanceRecord{mRec("update", true, protocol.UpdateCommandState_Pending, 0, protocol.UpdateReturnState_Back, "abcdef0123", false)})
	lr.SetServerMaintenancePresent(true)
	lr.SetServerMaintenance(info)
	var out strings.Builder
	renderList(lr, listWanted{}, &out)
	if s := out.String(); !strings.Contains(s, "server  rev=unreported  maint=update") || !strings.Contains(s, `last_update="12-19 06:50 restarted before it exited, back on abcdef01"`) {
		t.Errorf("server line:\n%s", s)
	}
	// A broken maintenance.json is said, not hidden.
	var bad protocol.MaintenanceInfo
	bad.SetErrorPresent(true)
	bad.SetError([]byte("maintenance.json: unexpected EOF"))
	lr.SetServerMaintenance(bad)
	out.Reset()
	renderList(lr, listWanted{}, &out)
	if s := out.String(); !strings.Contains(s, `maint=none maintenance_error="maintenance.json: unexpected EOF"`) {
		t.Errorf("server line with a broken file:\n%s", s)
	}
}

func TestListJSONMaintenance(t *testing.T) {
	ops := []protocol.MaintenanceOp{mOp("update", true), mOp("helpers", false)}
	rec := mRec("helpers", false, protocol.UpdateCommandState_Exited, 1, protocol.UpdateReturnState_Waiting, "", false)
	lr := &protocol.ListResultBody{Runners: []protocol.RunnerInfo{runnerWithMaint("gmk", ops, rec), runnerWithMaint("", nil)}}
	lr.RunnersLen = 2
	var out strings.Builder
	renderListJSONGroups(lr, listWanted{}, &out, nil)
	var doc struct {
		Runners []map[string]json.RawMessage `json:"runners"`
	}
	if err := json.Unmarshal([]byte(out.String()), &doc); err != nil {
		t.Fatal(err)
	}
	var m maintJSON
	if err := json.Unmarshal(doc.Runners[0]["maintenance"], &m); err != nil {
		t.Fatal(err)
	}
	if m.UpdaterHost != "gmk" || len(m.Ops) != 2 || m.Ops[1].Name != "helpers" || m.Ops[1].Restarts || len(m.Last) != 1 || m.Last[0].ExitCode != 1 || m.Last[0].Text == "" {
		t.Errorf("maintenance %+v", m)
	}
	if string(doc.Runners[1]["maintenance"]) != "null" {
		t.Errorf("a runner with none: %s, want null (the key always present)", doc.Runners[1]["maintenance"])
	}
}

func maintResult() MaintResult {
	var tid protocol.TaskID
	tid.Id[0] = 0xab
	var id protocol.RunnerID
	id.Id[0] = 1
	return MaintResult{
		Runner:   RunnerKeyUser{ID: id, Hostname: "lab"},
		Tasks:    []protocol.TaskID{tid},
		Updaters: []RunnerKeyUser{{ID: id, Hostname: "gmk"}},
		Offered:  []MaintOpView{{Name: "update", Restarts: true}, {Name: "helpers"}},
	}
}

func TestFormatMaintPerStatus(t *testing.T) {
	res := maintResult()
	for _, tc := range []struct {
		server bool
		name   string
		st     protocol.MaintStatus
		ok     bool
		want   string
	}{
		{false, "helpers", protocol.MaintStatus_Started, true, "runner maint 01000000 lab helpers: started on 01000000 gmk"},
		{false, "update", protocol.MaintStatus_InUse, false, "pass --force"},
		{false, "nope", protocol.MaintStatus_UnknownOperation, false, "offers: update (restarts), helpers"},
		{false, "update", protocol.MaintStatus_AmbiguousUpdater, false, "keep the machine's entries in one roots file"},
		{false, "update", protocol.MaintStatus_AlreadyRunning, false, "already running"},
		{true, "update", protocol.MaintStatus_Started, true, "server maint update: started"},
		{true, "update", protocol.MaintStatus_NotConfigured, false, "server maint: not configured"},
	} {
		got, ok := FormatMaint(tc.server, tc.name, tc.st, res)
		if ok != tc.ok || !strings.Contains(got, tc.want) {
			t.Errorf("%v %s %v: %q (ok %v), want %q", tc.server, tc.name, tc.st, got, ok, tc.want)
		}
	}
}

// No name: the machine's operations, not a refusal.
func TestMaintWithoutNameListsOperations(t *testing.T) {
	got, ok := FormatMaint(false, "", protocol.MaintStatus_UnknownOperation, maintResult())
	if !ok || !strings.Contains(got, "update (restarts)") || !strings.Contains(got, "helpers") || strings.Contains(got, "no such") {
		t.Errorf("%q ok=%v", got, ok)
	}
}

// A started operation that does not restart says so, and lists no task as
// ending; one that restarts lists them (found live, 2026-12-19: helpers
// claimed its machine's task would pause).
func TestFormatMaintStartedSaysWhatEnds(t *testing.T) {
	res := maintResult()
	got, _ := FormatMaint(false, "helpers", protocol.MaintStatus_Started, res)
	if strings.Contains(got, "ab000000") || !strings.Contains(got, "does not restart") {
		t.Errorf("helpers: %q", got)
	}
	got, _ = FormatMaint(false, "update", protocol.MaintStatus_Started, res)
	if !strings.Contains(got, "these tasks end when its runners restart: ab000000") {
		t.Errorf("update: %q", got)
	}
	got, _ = FormatMaint(true, "update", protocol.MaintStatus_Started, MaintResult{Tasks: res.Tasks, Offered: []MaintOpView{{Name: "update", Restarts: true}}})
	if !strings.Contains(got, "these tasks pause and are re-adopted when it restarts: ab000000") {
		t.Errorf("server update: %q", got)
	}
}

func TestFormatMaintInUseWording(t *testing.T) {
	got, ok := FormatMaint(false, "update", protocol.MaintStatus_InUse, maintResult())
	if ok || !strings.Contains(got, "refused: runner maint 01000000 lab update restarts its machine, which has live tasks (pass --force to run it anyway):") {
		t.Errorf("%q", got)
	}
}

// What the caller may not see is counted, never dropped: a machine with one
// live task it cannot see does not read as idle, and an updater it may not see
// does not read as none (runner-maint-bit spec §5).
func TestFormatMaintSaysWhatTheCallerMayNotSee(t *testing.T) {
	res := maintResult()
	res.Tasks, res.Hidden, res.Updaters = nil, 2, nil
	got, _ := FormatMaint(false, "update", protocol.MaintStatus_InUse, res)
	if !strings.Contains(got, "  2 task(s) you may not see") {
		t.Errorf("in_use: %q", got)
	}
	got, _ = FormatMaint(false, "update", protocol.MaintStatus_Started, res)
	if !strings.Contains(got, "a runner you may not see") || !strings.Contains(got, "restart: 2 task(s) you may not see") {
		t.Errorf("started: %q", got)
	}
	if o := MaintOffer(false, "update", protocol.MaintStatus_InUse, res); !o.NeedsForce || len(o.InTheWay) != 1 || o.InTheWay[0] != "2 task(s) you may not see" {
		t.Errorf("offer: %+v", o)
	}
	res = maintResult()
	res.Hidden = 1
	if o := MaintOffer(false, "update", protocol.MaintStatus_InUse, res); len(o.InTheWay) != 2 || o.InTheWay[1] != "and 1 task(s) you may not see" {
		t.Errorf("offer with one seen: %+v", o)
	}
}

func TestFormatMaintOutsideCondition(t *testing.T) {
	res := maintResult()
	res.Offered = res.Offered[1:]
	got, ok := FormatMaint(false, "update", protocol.MaintStatus_OutsideCondition, res)
	if ok || !strings.Contains(got, "outside your runner_maint condition, which admits on this runner: helpers") {
		t.Errorf("%q", got)
	}
	res.Offered = nil
	if got, _ := FormatMaint(false, "update", protocol.MaintStatus_OutsideCondition, res); !strings.Contains(got, "none that is offered") {
		t.Errorf("%q", got)
	}
}

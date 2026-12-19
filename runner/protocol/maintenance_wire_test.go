package protocol

import (
	"strings"
	"testing"
)

// Maintenance operations' messages (docs/superpowers/plans/2026-12-19-maintenance-operations.md, Task 2).

func maintName(s string) MaintenanceName {
	var n MaintenanceName
	n.SetName([]byte(s))
	return n
}

func maintOp(name string, restarts bool) MaintenanceOp {
	op := MaintenanceOp{Name: maintName(name)}
	op.SetRestarts(restarts)
	return op
}

func TestMaintenanceMessagesRoundTrip(t *testing.T) {
	var mt MaintenanceTargets
	mt.SetEntries([]MaintenanceTarget{
		{Target: updateTarget("self"), Op: maintOp("update", true)},
		{Target: updateTarget("self"), Op: maintOp("helpers", false)},
	})
	m := RunnerMessage{Kind: RunnerMessageType_MaintenanceTargets}
	m.SetMaintenanceTargets(mt)
	var back RunnerMessage
	if err := back.DecodeExact(m.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	got := back.MaintenanceTargets()
	if got == nil || len(got.Entries) != 2 || string(got.Entries[1].Op.Name.Name) != "helpers" || got.Entries[1].Op.Restarts() || !got.Entries[0].Op.Restarts() {
		t.Fatalf("maintenance_targets %+v", got)
	}

	me := MaintenanceEnded{Target: updateTarget("g"), Name: maintName("helpers"), Outcome: UpdateOutcome_Exited, ExitCode: 3}
	me.SetLogPath([]byte("/l"))
	m = RunnerMessage{Kind: RunnerMessageType_MaintenanceEnded}
	m.SetMaintenanceEnded(me)
	if err := back.DecodeExact(m.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if e := back.MaintenanceEnded(); e == nil || string(e.Name.Name) != "helpers" || e.ExitCode != 3 {
		t.Fatalf("maintenance_ended %+v", e)
	}

	rm := RunMaintenanceRequest{Target: updateTarget("g"), Name: maintName("helpers")}
	rm.SetBy([]byte("operator"))
	req := RunnerRequest{Kind: RunnerRequestType_RunMaintenance}
	req.SetRunMaintenance(rm)
	var rback RunnerRequest
	if err := rback.DecodeExact(req.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if r := rback.RunMaintenance(); r == nil || string(r.Name.Name) != "helpers" || string(r.By) != "operator" {
		t.Fatalf("run_maintenance %+v", r)
	}

	var sr ServerMaintRequest
	sr.Name = maintName("update")
	sr.SetForce(true)
	var tc TaskControlRequest
	tc.Header.Kind = TaskControlKind_ServerMaint
	tc.SetServerMaint(sr)
	var tback TaskControlRequest
	if err := tback.DecodeExact(tc.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if r := tback.ServerMaint(); r == nil || string(r.Name.Name) != "update" || !r.Force() {
		t.Fatalf("server_maint %+v", r)
	}

	rec := MaintenanceRecord{Name: maintName("update"), StartedMs: 7, Command: UpdateCommandState_Lost, Returned: UpdateReturnState_Back}
	rec.SetRestarts(true)
	rec.SetRev([]byte("abc"))
	var info MaintenanceInfo
	info.SetOps([]MaintenanceOp{maintOp("update", true)})
	info.SetRecords([]MaintenanceRecord{rec})
	info.SetErrorPresent(true)
	info.SetError([]byte("bad json"))
	var iback MaintenanceInfo
	if err := iback.DecodeExact(info.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if len(iback.Records) != 1 || iback.Records[0].Command != UpdateCommandState_Lost || iback.Error() == nil || string(*iback.Error()) != "bad json" || iback.UpdaterPresent() {
		t.Fatalf("maintenance info %+v", iback)
	}
}

// The list a runner advertises fits one control datagram at the parse-time
// bound: MaxMaintenanceListBytes summed over the entries, plus a flag byte each.
func TestMaintenanceTargetsFitsOneDatagram(t *testing.T) {
	var entries []MaintenanceTarget
	used := 0
	for i := 0; ; i++ {
		target := strings.Repeat(string(rune('a'+i%26)), 64)
		name := strings.Repeat("n", MaxMaintenanceNameLen)
		if used+MaintenanceEntryBytes(target, name) > MaxMaintenanceListBytes {
			break
		}
		used += MaintenanceEntryBytes(target, name)
		entries = append(entries, MaintenanceTarget{Target: updateTarget(target), Op: maintOp(name, true)})
	}
	var mt MaintenanceTargets
	mt.SetEntries(entries)
	m := RunnerMessage{Kind: RunnerMessageType_MaintenanceTargets}
	m.SetMaintenanceTargets(mt)
	if n := len(m.MustAppend([]byte{0})); n >= 1170 {
		t.Fatalf("maintenance_targets at its bound (%d entries) is %d bytes, not under 1170", len(entries), n)
	}
}

// RunnerInfo without maintenance encodes as before: the presence bit came
// out of reserved, and nothing follows it.
func TestRunnerInfoWithoutMaintenanceAddsNoBytes(t *testing.T) {
	var a RunnerInfo
	a.SetHostname([]byte("h"))
	plain := a.MustAppend(nil)
	var b RunnerInfo
	b.SetHostname([]byte("h"))
	b.SetMaintenancePresent(true)
	var info MaintenanceInfo
	info.SetOps([]MaintenanceOp{maintOp("update", true)})
	b.SetMaintenance(info)
	with := b.MustAppend(nil)
	if len(with) <= len(plain) {
		t.Fatalf("maintenance adds nothing: %d vs %d", len(with), len(plain))
	}
	var back RunnerInfo
	if err := back.DecodeExact(plain); err != nil || back.MaintenancePresent() {
		t.Fatalf("plain decodes with maintenance: %v %v", err, back.MaintenancePresent())
	}
}

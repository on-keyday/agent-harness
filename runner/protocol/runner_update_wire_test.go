package protocol

import (
	"bytes"
	"strings"
	"testing"
)

// runner update's messages (docs/superpowers/plans/2026-12-19-runner-update.md, Task 2).

func updateTarget(s string) UpdateTargetName {
	var n UpdateTargetName
	n.SetName([]byte(s))
	return n
}

func TestUpdateMessagesRoundTrip(t *testing.T) {
	var ut UpdateTargets
	ut.SetTargets([]UpdateTargetName{updateTarget("self"), updateTarget("lab-s2")})
	m := RunnerMessage{Kind: RunnerMessageType_UpdateTargets}
	m.SetUpdateTargets(ut)
	var back RunnerMessage
	if err := back.DecodeExact(m.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if got := back.UpdateTargets(); got == nil || len(got.Targets) != 2 || string(got.Targets[1].Name) != "lab-s2" {
		t.Fatalf("update_targets %+v", got)
	}

	ue := UpdateEnded{Target: updateTarget("lab-s2"), Outcome: UpdateOutcome_Exited, ExitCode: -3}
	ue.SetLogPath([]byte("/s/harness/runner-update/lab-s2.log"))
	m = RunnerMessage{Kind: RunnerMessageType_UpdateEnded}
	m.SetUpdateEnded(ue)
	back = RunnerMessage{}
	if err := back.DecodeExact(m.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if got := back.UpdateEnded(); got == nil || got.ExitCode != -3 || got.Outcome != UpdateOutcome_Exited || !strings.HasSuffix(string(got.LogPath), "lab-s2.log") {
		t.Fatalf("update_ended %+v", got)
	}

	ru := RunUpdateRequest{Target: updateTarget("self")}
	ru.SetBy([]byte("operator"))
	req := RunnerRequest{Kind: RunnerRequestType_RunUpdate}
	req.SetRunUpdate(ru)
	var breq RunnerRequest
	if err := breq.DecodeExact(req.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if got := breq.RunUpdate(); got == nil || string(got.Target.Name) != "self" || string(got.By) != "operator" {
		t.Fatalf("run_update %+v", got)
	}

	var body RunnerUpdateBody
	body.SetUnresolved([]UpdateTargetName{updateTarget("lab-s3")})
	var bb RunnerUpdateBody
	if err := bb.DecodeExact(body.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if len(bb.Unresolved) != 1 || string(bb.Unresolved[0].Name) != "lab-s3" {
		t.Fatalf("body %+v", bb)
	}

	var rq RunnerUpdateRequest
	rq.SetPrefix([]byte("fb741af6"))
	rq.SetForce(true)
	var brq RunnerUpdateRequest
	if err := brq.DecodeExact(rq.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if string(brq.Prefix) != "fb741af6" || !brq.Force() {
		t.Fatalf("request %+v", brq)
	}
}

// The advertised list rides one control datagram: 8 targets of 64 bytes, with
// the AppKind byte, under the 1170-byte UDP floor the control sends are
// checked against (runner/control_send_test.go).
func TestUpdateTargetsFitsOneDatagram(t *testing.T) {
	var targets []UpdateTargetName
	for i := 0; i < 8; i++ {
		targets = append(targets, updateTarget(strings.Repeat("x", 64)))
	}
	var ut UpdateTargets
	ut.SetTargets(targets)
	m := RunnerMessage{Kind: RunnerMessageType_UpdateTargets}
	m.SetUpdateTargets(ut)
	if n := len(m.MustAppend([]byte{0})); n >= 1170 {
		t.Fatalf("update_targets at its bound is %d bytes, not under 1170", n)
	}
}

// RunnerInfo without an updater encodes as before the field existed: the
// presence bit came out of reserved, and nothing follows it.
func TestRunnerInfoWithoutUpdaterAddsNoBytes(t *testing.T) {
	var a RunnerInfo
	a.SetHostname([]byte("h"))
	plain := a.MustAppend(nil)
	var b RunnerInfo
	b.SetHostname([]byte("h"))
	var u RunnerKeyUser
	u.SetHostname([]byte("gmk"))
	b.SetUpdaterPresent(true)
	b.SetUpdater(u)
	with := b.MustAppend(nil)
	if len(with) <= len(plain) {
		t.Fatalf("an updater adds no bytes: %d vs %d", len(with), len(plain))
	}
	var back RunnerInfo
	if err := back.DecodeExact(with); err != nil {
		t.Fatal(err)
	}
	if got := back.Updater(); got == nil || string(got.Hostname) != "gmk" {
		t.Fatalf("updater %+v", got)
	}
	var none RunnerInfo
	if err := none.DecodeExact(plain); err != nil || none.Updater() != nil {
		t.Fatalf("plain decodes with updater %+v, %v", none.Updater(), err)
	}
	_ = bytes.Equal
}

// The last update of a runner's machine rides its row (runner update: the
// outcome is read there, not notified).
func TestRunnerInfoCarriesTheLastUpdate(t *testing.T) {
	var r RunnerInfo
	r.SetHostname([]byte("h"))
	rec := RunnerUpdateRecord{StartedMs: 1_800_000_000_000, Command: UpdateCommandState_Exited, ExitCode: 3, Returned: UpdateReturnState_Back}
	rec.SetRev([]byte("abcdef0123456789abcdef0123456789abcdef01"))
	rec.SetSameBuild(true)
	r.SetLastUpdatePresent(true)
	r.SetLastUpdate(rec)
	var back RunnerInfo
	if err := back.DecodeExact(r.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	got := back.LastUpdate()
	if got == nil || got.ExitCode != 3 || got.Returned != UpdateReturnState_Back || !got.SameBuild() || len(got.Rev) != 40 {
		t.Fatalf("last update %+v", got)
	}
}

package protocol

import "testing"

// A-D33: the PTY is its own axis. The open request says whether it asked
// (pty_set) and what (pty); OpenExec carries the server's resolved answer as
// no_pty, so an older server's zero means a PTY as before; TaskInfo and
// TaskStatusEvent report it the same way round.
func TestPtyBitsRoundTrip(t *testing.T) {
	var run, runOut RunOptions
	run.PutPty(false)
	if err := runOut.DecodeExact(run.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if !runOut.PtySet() || runOut.Pty() || runOut.RecordSet() {
		t.Fatalf("run bits: pty_set=%v pty=%v record_set=%v", runOut.PtySet(), runOut.Pty(), runOut.RecordSet())
	}
	run.PutPty(true)
	if err := runOut.DecodeExact(run.MustAppend(nil)); err != nil || !runOut.Pty() {
		t.Fatalf("run pty=%v err=%v", runOut.Pty(), err)
	}

	var oe OpenExecRunnerRequest
	oe.SetNoPty(true)
	var oeOut OpenExecRunnerRequest
	if err := oeOut.DecodeExact(oe.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if !oeOut.NoPty() || oeOut.Oneshot() {
		t.Fatalf("OpenExec bits: no_pty=%v oneshot=%v", oeOut.NoPty(), oeOut.Oneshot())
	}
	var zero OpenExecRunnerRequest
	if err := oeOut.DecodeExact(zero.MustAppend(nil)); err != nil || oeOut.NoPty() {
		t.Fatalf("zero OpenExec decodes no_pty=%v err=%v", oeOut.NoPty(), err)
	}

	var ti TaskInfo
	ti.SetNoPty(true)
	var tiOut TaskInfo
	if err := tiOut.DecodeExact(ti.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if !tiOut.NoPty() {
		t.Fatalf("TaskInfo bits: no_pty=%v", tiOut.NoPty())
	}

	var ev TaskStatusEvent
	ev.SetNoPty(true)
	var evOut TaskStatusEvent
	if err := evOut.DecodeExact(ev.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if !evOut.NoPty() {
		t.Fatalf("TaskStatusEvent bits: no_pty=%v", evOut.NoPty())
	}
}

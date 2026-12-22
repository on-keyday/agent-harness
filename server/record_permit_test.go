package server

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// A retention permit covers the run it was checked against: passed for
// another run, SetRetention answers as for a missing run and keeps nothing.
func TestSetRetentionRefusesAnUncoveredRun(t *testing.T) {
	s := newRecStore(t, 64<<20, 1<<30)
	now := time.Now()
	for _, run := range []uint32{1, 2} {
		w, _ := s.OpenRun(recTask, run, now.Add(-time.Hour))
		_ = w.Append(recEntry(1, "x"))
		_ = w.Close(now)
	}
	run1 := gate.TestPermit[gate.RecordRetention](recTask, 1)
	beforeForever, beforeTTL, _ := s.Retention(recTask, 2)
	if err := s.SetRetention(run1, recTask, 2, false, 7*time.Minute, now); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("run 1's permit on run 2: err %v, want not-exist", err)
	}
	if f, ttl, _ := s.Retention(recTask, 2); f != beforeForever || ttl != beforeTTL {
		t.Fatalf("run 2's retention changed under run 1's permit: (%t, %v) → (%t, %v)", beforeForever, beforeTTL, f, ttl)
	}
	if err := s.SetRetention(run1, recTask, 1, false, 7*time.Minute, now); err != nil {
		t.Fatalf("run 1's own permit: %v", err)
	}
	if f, ttl, _ := s.Retention(recTask, 1); f || ttl != 7*time.Minute {
		t.Fatalf("run 1 under its own permit: (%t, %v), want (false, 7m)", f, ttl)
	}
}

// RecordKeep's "run 0" means the latest run, resolved once, at the check: the
// permit names that run and the write lands on it, so a run opened between
// the check and the write keeps its own retention (the S4 shape B1 closed for
// forwards).
func TestRecordKeepWritesTheRunItChecked(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry(), Records: newRecStore(t, 64<<20, 1<<30)}
	cid := tcid("op")
	recordOperator(h, cid)
	now := time.Now()
	w, _ := h.Records.OpenRun(recTask, 1, now.Add(-time.Hour))
	_ = w.Append(recEntry(1, "x"))
	_ = w.Close(now)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RecordKeep}}
	req.SetRecordKeep(protocol.RecordKeepRequest{})
	keep := gate.TestPermit[gate.RecordKeepClause]("", 0)
	ret, v := pOf(h, cid).RequireRetention(keep, req, recTask, 0, false, 7*time.Minute)
	if v.Kind != gate.Allowed || ret.Object() != 1 {
		t.Fatalf("RequireRetention(run 0): %+v, object %d; want allowed for run 1", v, ret.Object())
	}
	// A newer run opens between the check and the write.
	w2, _ := h.Records.OpenRun(recTask, 2, now)
	defer w2.Detach()
	_ = w2.Append(recEntry(1, "y"))
	before2F, before2T, _ := h.Records.Retention(recTask, 2)
	if err := h.Records.SetRetention(ret, recTask, uint32(ret.Object()), false, 7*time.Minute, now); err != nil {
		t.Fatalf("SetRetention: %v", err)
	}
	if f, ttl, _ := h.Records.Retention(recTask, 1); f || ttl != 7*time.Minute {
		t.Fatalf("run 1: (%t, %v), want (false, 7m)", f, ttl)
	}
	if f, ttl, _ := h.Records.Retention(recTask, 2); f != before2F || ttl != before2T {
		t.Fatalf("run 2 changed: (%t, %v) → (%t, %v)", before2F, before2T, f, ttl)
	}
}

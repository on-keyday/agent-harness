package server

import (
	"encoding/hex"
	"log/slog"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// lastHelloAnswer decodes the RunnerHelloResponse the handler sent last.
func lastHelloAnswer(t *testing.T, c *fakeConn) protocol.RunnerHelloResponse {
	t.Helper()
	sent := c.Sent()
	for i := len(sent) - 1; i >= 0; i-- {
		var rr protocol.RunnerRequest
		if len(sent[i]) < 2 || rr.DecodeExact(sent[i][1:]) != nil {
			continue
		}
		if r := rr.RunnerHelloResponse(); rr.Kind == protocol.RunnerRequestType_RunnerHelloResponse && r != nil {
			return *r
		}
	}
	t.Fatal("no RunnerHelloResponse was sent")
	return protocol.RunnerHelloResponse{}
}

// answerRig registers a hello reporting 3 held tasks and answers with res.
func answerRig(t *testing.T, bodiesV2 bool, res ReadoptResult) protocol.RunnerHelloResponse {
	t.Helper()
	h := newTestHandler(t)
	conn := &fakeConn{id: buildTestCID("ws:127.0.0.1:8539-93")}
	rh := &RunnerHandler{Registry: h.Registry, Tasks: h.Tasks, Now: time.Now, Facts: gateFacts{h},
		OnHeldTasksReported: func(protocol.RunnerID, protocol.HeldTasksReport) ReadoptResult { return res }}
	var hl protocol.RunnerHello
	hl.Version = 1
	hl.RunnerId.Id[0] = 0x93
	hl.MaxTasks = 4
	hl.SetBodiesV2(bodiesV2)
	tasks := make([]protocol.HeldTask, 3)
	for i := range tasks {
		tasks[i].TaskId.Id[0] = byte(i + 1)
	}
	hl.Held.SetTasks(tasks)
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_Hello}
	m.SetHello(hl)
	rh.Handle(conn, encodeRunnerMessage(t, m))
	return lastHelloAnswer(t, conn)
}

func tidN(n byte) protocol.TaskID {
	var id protocol.TaskID
	id.Id[0] = n
	return id
}

// Bodies-streamed spec B10: a bodies_v2 runner is answered with a bitmap over
// its report's order, and told this server reads streamed bodies (B6).
func TestBodiesV2AnswerIsABitmap(t *testing.T) {
	r := answerRig(t, true, ReadoptResult{Accepted: []protocol.TaskID{tidN(1), tidN(3)}, AcceptedIdx: []int{0, 2}})
	if !r.AcceptedBitmapPresent() || !r.ReadsStreamedBodies() {
		t.Fatalf("bits: bitmap=%v reads=%v", r.AcceptedBitmapPresent(), r.ReadsStreamedBodies())
	}
	if len(r.Accepted) != 0 {
		t.Fatalf("inline accepted %d ids beside the bitmap", len(r.Accepted))
	}
	bm := r.AcceptedBitmap()
	if bm == nil {
		t.Fatal("no bitmap")
	}
	got, ok := protocol.DecodeAcceptedBitmap(*bm, 3)
	if !ok || !got[0] || got[1] || !got[2] {
		t.Fatalf("bitmap %v ok=%v, want [true false true]", got, ok)
	}
}

// G4: a runner that did not say bodies_v2 gets today's id list and no new bit.
func TestOldHelloGetsTheIdList(t *testing.T) {
	r := answerRig(t, false, ReadoptResult{Accepted: []protocol.TaskID{tidN(1), tidN(3)}, AcceptedIdx: []int{0, 2}})
	if r.AcceptedBitmapPresent() || r.ReadsStreamedBodies() {
		t.Fatal("a new bit reached a runner that predates it")
	}
	if len(r.Accepted) != 2 || r.Accepted[1] != tidN(3) {
		t.Fatalf("accepted %v", r.Accepted)
	}
}

// Review Focus 3: a declined answer still carries the (empty) bitmap and the
// bit, so the runner reads Declined, not a refusal.
func TestDeclinedBodiesV2Answer(t *testing.T) {
	r := answerRig(t, true, ReadoptResult{Declined: true})
	if !r.Declined() || !r.AcceptedBitmapPresent() || !r.ReadsStreamedBodies() {
		t.Fatalf("declined=%v bitmap=%v reads=%v", r.Declined(), r.AcceptedBitmapPresent(), r.ReadsStreamedBodies())
	}
	if bm := r.AcceptedBitmap(); bm == nil || len(*bm) != 0 {
		t.Fatalf("bitmap %v, want present and empty", bm)
	}
}

// AcceptedIdx names the report positions that were accepted, in the same pass
// as Accepted: index 1 is refused (hold id from a previous shutdown).
func TestReadoptReportsAcceptedIndexes(t *testing.T) {
	var mine protocol.RunnerID
	mine.Id[0] = 0xaa
	store, _ := storeWithWAL(t)
	srv := &Server{tasks: store, registry: NewRegistry(), cfg: Config{Logger: slog.Default(), DataDir: t.TempDir()}}
	var hold protocol.HoldID
	hold.Id[0] = 0xc0
	holdHex := hex.EncodeToString(hold.Id[:])
	held := make([]protocol.HeldTask, 3)
	for i := range held {
		id := runningTask(t, store, mine)
		if err := store.MarkHold(id, mine.Hex(), holdHex, time.Now().Add(time.Hour).UnixNano()); err != nil {
			t.Fatal(err)
		}
		raw, _ := hex.DecodeString(id)
		copy(held[i].TaskId.Id[:], raw)
	}
	held[1].TaskId.Id[0] ^= 0xff // unknown: refused
	report := protocol.HeldTasksReport{HoldId: hold}
	report.SetTasks(held)

	res := srv.readoptHeldTasks(mine, report)
	if len(res.AcceptedIdx) != 2 || res.AcceptedIdx[0] != 0 || res.AcceptedIdx[1] != 2 {
		t.Fatalf("AcceptedIdx %v, want [0 2]", res.AcceptedIdx)
	}
}

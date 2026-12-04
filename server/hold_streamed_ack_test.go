package server

import (
	"encoding/hex"
	"log/slog"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// streamedAckRun runs RunHoldSequence for one runner holding one task, with a
// 100 ms ack timeout. At 60 ms it announces a streamed ack; ackAt later it
// delivers the ack. It returns how many tasks were held.
func streamedAckRun(t *testing.T, ackAt time.Duration) int {
	t.Helper()
	s, _ := storeWithWAL(t)
	srv := &Server{tasks: s, registry: NewRegistry(),
		cfg: Config{Logger: slog.Default(), DataDir: t.TempDir(), HoldWindow: time.Minute, HoldAckTimeout: 100 * time.Millisecond}}
	var rid protocol.RunnerID
	rid.Id[0] = 0xab
	id := runningTask(t, s, rid)
	conn := &fakeConn{id: buildTestCID("ws:127.0.0.1:8539-94")}
	if _, err := srv.registry.Add(&RunnerEntry{ID: conn.id, Identity: rid, Conn: conn, MaxTasks: 4}); err != nil {
		t.Fatal(err)
	}

	got := make(chan int, 1)
	go func() { got <- srv.RunHoldSequence() }()

	var hold protocol.HoldID
	waitFor(t, func() bool {
		for _, b := range conn.Sent() {
			var rr protocol.RunnerRequest
			if len(b) > 1 && rr.DecodeExact(b[1:]) == nil && rr.Kind == protocol.RunnerRequestType_HoldTasks {
				hold = rr.HoldTasks().HoldId
				return true
			}
		}
		return false
	})
	time.Sleep(60 * time.Millisecond)
	srv.deliverHoldTasksAckPending(rid.Hex())
	time.Sleep(ackAt - 60*time.Millisecond)
	var tid protocol.TaskID
	raw, _ := hex.DecodeString(id)
	copy(tid.Id[:], raw)
	ack := protocol.HoldTasksAck{HoldId: hold}
	ack.SetTasks([]protocol.TaskID{tid})
	srv.deliverHoldTasksAck(rid.Hex(), ack)
	select {
	case n := <-got:
		return n
	case <-time.After(3 * time.Second):
		t.Fatal("RunHoldSequence did not return")
		return -1
	}
}

// Bodies-streamed spec B12: the ack timeout covers the arrival of
// hold_tasks_ack_streamed; its body then gets one more ack timeout.
func TestStreamedAckWithinExtensionIsCounted(t *testing.T) {
	if n := streamedAckRun(t, 150*time.Millisecond); n != 1 {
		t.Fatalf("held %d, want 1: an ack whose body came inside the extension was dropped", n)
	}
}

func TestStreamedAckPastExtensionIsNotCounted(t *testing.T) {
	if n := streamedAckRun(t, 250*time.Millisecond); n != 0 {
		t.Fatalf("held %d, want 0: the extension is one ack timeout, not open-ended", n)
	}
}

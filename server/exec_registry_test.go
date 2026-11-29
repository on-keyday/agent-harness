package server

import (
	"github.com/on-keyday/agent-harness/server/gate"
	"testing"
	"time"

	"github.com/on-keyday/objtrsf/objproto"
)

func TestExecRegistry(t *testing.T) {
	r := newExecRegistry()

	// Ids start at 1: 0 must never be a real id, so a zero-valued field is
	// unambiguously "none" — the forward registry's counter draws the same line.
	id1 := r.add(&execRun{taskIDHex: "aaaa", argv: []string{"ls"}})
	if id1 != 1 {
		t.Errorf("first id = %d, want 1", id1)
	}
	id2 := r.add(&execRun{taskIDHex: "bbbb", argv: []string{"true"}})
	if id2 != 2 {
		t.Errorf("second id = %d, want 2", id2)
	}

	if _, ok := r.get(id1); !ok {
		t.Error("get on a live id must find it")
	}
	if n := r.countForTask("aaaa"); n != 1 {
		t.Errorf("countForTask(aaaa) = %d, want 1", n)
	}
	if n := r.countForTask("cccc"); n != 0 {
		t.Errorf("countForTask on a task with none = %d, want 0", n)
	}
	if got := len(r.list("")); got != 2 {
		t.Errorf("list(all) = %d entries, want 2", got)
	}
	if got := r.list("aaaa"); len(got) != 1 || got[0].taskIDHex != "aaaa" {
		t.Errorf("list(aaaa) = %+v, want just the aaaa entry", got)
	}

	if _, ok := r.remove(gate.EndExec(gate.TestPermit[gate.ExecKill]("", 0)), id1); !ok {
		t.Error("remove on a live id must report it")
	}
	if _, ok := r.get(id1); ok {
		t.Error("a removed entry must be gone")
	}
	// Removing twice is not an error: a runner can report a finish for an exec
	// whose client already went away and took the registration with it.
	if _, ok := r.remove(gate.EndExec(gate.TestPermit[gate.ExecKill]("", 0)), id1); ok {
		t.Error("removing twice must report not-found, not succeed")
	}
	if n := r.countForTask("aaaa"); n != 0 {
		t.Errorf("countForTask after removal = %d, want 0", n)
	}
}

// The listing must be ordered so two calls agree: the operator reads it as a
// table, and an unstable order makes a stable set look like it is churning.
func TestExecRegistryListIsOrdered(t *testing.T) {
	r := newExecRegistry()
	for i := 0; i < 5; i++ {
		r.add(&execRun{taskIDHex: "aaaa", argv: []string{"x"}})
	}
	first := r.list("")
	second := r.list("")
	if len(first) != 5 {
		t.Fatalf("list returned %d entries, want 5", len(first))
	}
	for i := range first {
		if first[i].execID != second[i].execID {
			t.Fatalf("list order differs between calls at %d", i)
		}
		if i > 0 && first[i-1].execID > first[i].execID {
			t.Fatalf("list is not ascending by id at %d", i)
		}
	}
}

// The lazy accessor must hand back the SAME registry every time, or two
// callers would register into different maps and each would see half the
// execs.
func TestExecsAccessorIsStable(t *testing.T) {
	h := &TaskHandler{}
	recordOperator(h, objproto.ConnectionID{})
	a := h.execs()
	b := h.execs()
	if a != b {
		t.Error("execs() returned two different registries")
	}
	id := a.add(&execRun{taskIDHex: "aaaa"})
	if _, ok := b.get(id); !ok {
		t.Error("an entry added through one accessor is invisible through another")
	}
}

// An exec whose client connection has already been torn down must not be
// registered: the connection's DropExecRunsForConn has run and will not run
// again, so a late registration would leave the child running with nothing to
// stop it. The open now runs off the receive loop, which is what made "late"
// possible.
func TestExecRegistryRefusesAConnectionAlreadyDropped(t *testing.T) {
	r := newExecRegistry()
	r.markConnGone(objproto.MustParseConnectionID("ws:127.0.0.1:1-1"), 0)
	// 0 is never a real id, so it is the refusal.
	if id := r.add(&execRun{clientCID: objproto.MustParseConnectionID("ws:127.0.0.1:1-1")}); id != 0 {
		t.Fatalf("registered exec %d for a connection that was already dropped", id)
	}
	if id := r.add(&execRun{clientCID: objproto.MustParseConnectionID("ws:127.0.0.1:2-2")}); id == 0 {
		t.Fatal("refused an exec for a live connection")
	}
}

// The record of dropped connections is only needed while an open can still be
// in flight; it must not grow for the life of the server.
func TestExecRegistryForgetsOldDroppedConnections(t *testing.T) {
	r := newExecRegistry()
	r.markConnGone(tcid("old"), 0)
	r.gone[goneConn{cid: tcid("old")}] = time.Now().Add(-2 * time.Minute)
	r.markConnGone(tcid("new"), 0)
	if _, still := r.gone[goneConn{cid: tcid("old")}]; still {
		t.Fatal("a connection dropped two minutes ago is still remembered")
	}
}

// A client that reconnects comes back on the SAME cid: harness-tui resolves
// its `-*` id once and keeps one endpoint for its life. The drop of its old
// connection must not refuse the new one's execs (which surfaced through the
// TUI's ssh-gateway as `exec: InternalError` after a sleep and resume). The new
// connection is a new generation, so the old drop does not name it; and the
// old generation stays refused (review of P2b, I-1), even after the new one
// drops too.
func TestExecRegistryAcceptsAReconnectOnTheSameCID(t *testing.T) {
	r := newExecRegistry()
	r.markConnGone(tcid("tui"), 1)
	if id := r.add(&execRun{clientCID: tcid("tui"), clientGen: 2}); id == 0 {
		t.Fatal("refused an exec from a new connection on a reused cid")
	}
	r.markConnGone(tcid("tui"), 2)
	if id := r.add(&execRun{clientCID: tcid("tui"), clientGen: 1}); id != 0 {
		t.Fatal("a late exec of the first connection was registered after both drops")
	}
}

// The drop record is kept only while an open can be in flight (goneTTL); an
// older one must not refuse anything, even when no later drop has pruned it.
func TestExecRegistryIgnoresADropOlderThanGoneTTL(t *testing.T) {
	r := newExecRegistry()
	r.markConnGone(tcid("tui"), 0)
	r.gone[goneConn{cid: tcid("tui")}] = time.Now().Add(-2 * goneTTL)
	if id := r.add(&execRun{clientCID: tcid("tui")}); id == 0 {
		t.Fatal("a drop older than goneTTL still refuses the cid")
	}
}

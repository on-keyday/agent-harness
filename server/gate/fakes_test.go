package gate

import (
	"encoding/hex"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// fakeTask is one task as fakeFacts holds it: its record, the credential key a
// connection must have proved (zero for a non-credential), and whether it holds
// anything now.
type fakeTask struct {
	rec  Record
	key  [32]byte
	dead bool
}

type fakeFacts struct{ tasks map[string]fakeTask }

func newFakeFacts() *fakeFacts { return &fakeFacts{tasks: map[string]fakeTask{}} }

func (f *fakeFacts) LiveRecord(task protocol.TaskID, credKey [32]byte) (Record, bool) {
	t, ok := f.tasks[hexOf(task)]
	if !ok || t.dead || t.key != credKey {
		return Record{}, false
	}
	return t.rec, true
}

func (f *fakeFacts) Children() map[string][]string {
	out := map[string][]string{}
	for id, t := range f.tasks {
		if t.rec.Creator.Id != ([16]byte{}) {
			out[hexOf(t.rec.Creator)] = append(out[hexOf(t.rec.Creator)], id)
		}
	}
	return out
}

func (f *fakeFacts) TaskExists(taskHex string) bool { _, ok := f.tasks[taskHex]; return ok }

// add puts a task with grant g created by creator (zero for none) and returns
// its id.
func (f *fakeFacts) add(n byte, creator protocol.TaskID, g authority.Grant) protocol.TaskID {
	id := protocol.TaskID{Id: [16]byte{n}}
	f.tasks[hexOf(id)] = fakeTask{rec: Record{Grant: g, Creator: creator}}
	return id
}

func (f *fakeFacts) setScope(id protocol.TaskID, s authority.Scope) {
	t := f.tasks[hexOf(id)]
	t.rec.Grant.Scope = s
	f.tasks[hexOf(id)] = t
}

func hexOf(id protocol.TaskID) string { return hex.EncodeToString(id.Id[:]) }

// family is p → c → g, and u a stranger with no creator. c holds every bit
// over the default subtree scope.
func family() (f *fakeFacts, p, c, g, u protocol.TaskID) {
	f = newFakeFacts()
	all := authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree}}
	p = f.add(1, protocol.TaskID{}, all)
	c = f.add(2, p, all)
	g = f.add(3, c, all)
	u = f.add(4, protocol.TaskID{}, all)
	return
}

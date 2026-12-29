package gate

import (
	"encoding/hex"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// fakeTask is one task as fakeFacts holds it: its record, the credential key a
// connection must have proved (zero for a non-credential), and whether it holds
// anything now.
type fakeTask struct {
	rec  Record
	key  [32]byte
	dead bool
}

type fakeRetention struct {
	forever bool
	ttl     time.Duration
}

type fakeFacts struct {
	tasks     map[string]fakeTask
	ended     map[string]bool
	runs      map[string]uint32 // a task's current run
	forwards  map[uint64]ForwardFacts
	execs     map[uint64]ExecFacts
	retention map[string]fakeRetention                    // key: task hex + "/" + run
	retReads  int                                         // how many RecordRetention calls were made
	gens      map[objproto.ConnectionID]uint64            // recorded identities' generations
	runners   map[objproto.ConnectionID]protocol.RunnerID // current runner connections

	recordDefault bool
	schedules     map[string]StoredSchedule
	issues        map[string]string // task hex → the issue its row names
	board         fakeBoard
	serves        map[string]protocol.TaskID // runner key → the one user it serves
	rf            fakeRunnerFacts
}

func newFakeFacts() *fakeFacts {
	f := &fakeFacts{tasks: map[string]fakeTask{}, ended: map[string]bool{}, runs: map[string]uint32{},
		forwards: map[uint64]ForwardFacts{}, execs: map[uint64]ExecFacts{},
		retention: map[string]fakeRetention{}, gens: map[objproto.ConnectionID]uint64{},
		runners: map[objproto.ConnectionID]protocol.RunnerID{}, schedules: map[string]StoredSchedule{}}
	f.board.init()
	f.rf = fakeRunnerFacts{owns: map[string]bool{}, last: map[string]protocol.RunnerID{}, grants: map[[16]byte]objproto.ConnectionID{}, awaited: map[string]bool{}}
	return f
}

func (f *fakeFacts) RecordDefault() bool { return f.recordDefault }

func (f *fakeFacts) Schedule(id string) (StoredSchedule, bool) {
	s, ok := f.schedules[id]
	return s, ok
}

func (f *fakeFacts) IssueOfTask(taskHex string) (string, bool) {
	i, ok := f.issues[taskHex]
	return i, ok
}

func (f *fakeFacts) ForwardOf(id uint64) (ForwardFacts, bool) {
	fw, ok := f.forwards[id]
	return fw, ok
}
func (f *fakeFacts) ExecOf(id uint64) (ExecFacts, bool) { e, ok := f.execs[id]; return e, ok }

func retKey(task string, run uint32) string { return task + "/" + string(rune('0'+run)) }

func (f *fakeFacts) RecordRetention(task string, run uint32) (bool, time.Duration, uint32, bool) {
	f.retReads++
	r, ok := f.retention[retKey(task, run)]
	return r.forever, r.ttl, run, ok
}

// RunEnded: a task marked ended has ended every run; otherwise only a run
// other than the one in runs (the current one) has.
func (f *fakeFacts) RunEnded(task string, run uint32) bool {
	if f.ended[task] {
		return true
	}
	cur, ok := f.runs[task]
	return ok && run != 0 && run != cur
}

func (f *fakeFacts) ConnGeneration(cid objproto.ConnectionID) (uint64, bool) {
	g, ok := f.gens[cid]
	return g, ok
}

func (f *fakeFacts) RunnerConnCurrent(cid objproto.ConnectionID) bool {
	_, ok := f.runners[cid]
	return ok
}

func (f *fakeFacts) RunnerCurrentFor(cid objproto.ConnectionID, r protocol.RunnerID) bool {
	cur, ok := f.runners[cid]
	return ok && cur == r
}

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

// RunnerServes: every runner serves everybody, unless the test says which do.
func (f *fakeFacts) RunnerServes(key []byte, owner protocol.TaskID) bool {
	return f.serves == nil || f.serves[string(key)] == owner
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

// fakeBoard answers the board's reach decisions (agentboard's, through
// Facts) from sets: a connection's decisions keyed "cid|topic", a task's
// keyed "hex|topic".
type fakeBoard struct {
	publishable, readable, subscribes map[string]bool // cid|topic
	publishableBy, grantableBy        map[string]bool // task hex|topic
	seqTopic                          map[uint64]string
	archiveTopic                      map[string]string
	strangers                         map[string]bool // tasks no connection state belongs to
}

func (b *fakeBoard) init() {
	if b.publishable == nil {
		*b = fakeBoard{publishable: map[string]bool{}, readable: map[string]bool{}, subscribes: map[string]bool{},
			publishableBy: map[string]bool{}, grantableBy: map[string]bool{},
			seqTopic: map[uint64]string{}, archiveTopic: map[string]string{}, strangers: map[string]bool{}}
	}
}

func cidKey(cid objproto.ConnectionID, topic string) string { return cid.String() + "|" + topic }

// The fake's connection states belong to whichever task asks, except a task
// listed in strangers.
func (f *fakeFacts) BoardPublishable(cid objproto.ConnectionID, task protocol.TaskID, topic string) bool {
	return !f.board.strangers[hexOf(task)] && f.board.publishable[cidKey(cid, topic)]
}
func (f *fakeFacts) BoardReadable(cid objproto.ConnectionID, task protocol.TaskID, topic string) bool {
	return !f.board.strangers[hexOf(task)] && f.board.readable[cidKey(cid, topic)]
}
func (f *fakeFacts) BoardSubscribes(cid objproto.ConnectionID, task protocol.TaskID, topic string) bool {
	return !f.board.strangers[hexOf(task)] && f.board.subscribes[cidKey(cid, topic)]
}
func (f *fakeFacts) BoardPublishableBy(task protocol.TaskID, topic string) bool {
	return f.board.publishableBy[hexOf(task)+"|"+topic]
}
func (f *fakeFacts) BoardGrantableBy(task protocol.TaskID, topic string) bool {
	return f.board.grantableBy[hexOf(task)+"|"+topic]
}
func (f *fakeFacts) BoardSeqTopic(seq uint64) (string, bool) {
	t, ok := f.board.seqTopic[seq]
	return t, ok
}
func (f *fakeFacts) BoardArchiveTopic(id string) (string, bool) {
	t, ok := f.board.archiveTopic[id]
	return t, ok
}

// fakeRunnerFacts: which connection owns which task, which runner a grant was
// issued on, and which answers are awaited.
type fakeRunnerFacts struct {
	owns    map[string]bool              // cid|taskHex
	last    map[string]protocol.RunnerID // by taskHex
	grants  map[[16]byte]objproto.ConnectionID
	awaited map[string]bool // cid|kind|requestID
}

func (f *fakeFacts) RunnerOwnsTask(cid objproto.ConnectionID, taskHex string) bool {
	return f.rf.owns[cid.String()+"|"+taskHex]
}
func (f *fakeFacts) LastRunner(taskHex string) (protocol.RunnerID, bool) {
	r, ok := f.rf.last[taskHex]
	return r, ok
}
func (f *fakeFacts) DataPlaneGrantRunner(grant [16]byte) (objproto.ConnectionID, bool) {
	c, ok := f.rf.grants[grant]
	return c, ok
}
func (f *fakeFacts) AwaitsAnswer(cid objproto.ConnectionID, kind AnswerKind, requestID uint32) bool {
	return f.rf.awaited[awaitKey(cid, kind, requestID)]
}
func awaitKey(cid objproto.ConnectionID, kind AnswerKind, requestID uint32) string {
	return cid.String() + "|" + string(rune('0'+kind)) + "|" + string(rune(requestID))
}

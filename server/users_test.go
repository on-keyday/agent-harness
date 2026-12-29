package server

import (
	"bytes"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/pubsub"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/agent-harness/topics"
	"github.com/on-keyday/objtrsf/objproto"
)

// addUser adds a user as the operator would, with what a user may hold.
func addUser(t *testing.T, h *TaskHandler, name string) string {
	t.Helper()
	_, pub := newCredentialKey(t)
	id, err := h.Tasks.CreateUser(protocol.OperatorOn(protocol.ClientSurface_Cli),
		authority.Grant{Caps: authority.UserDefaultCaps, DelegateCaps: authority.UserDefaultCaps}, pub, time.Time{}, name)
	if err != nil {
		t.Fatalf("add user %s: %v", name, err)
	}
	return id
}

func countEvents(t *testing.T, s *Server, cid objproto.ConnectionID, topic string) func() int {
	t.Helper()
	tp := &recordingTransport{}
	sub := joinAsConnection(s, pubsub.NewSubscriber(cid, tp), cid)
	s.pubsub.Subscribe(1, topic, "t", sub)
	return func() int {
		if tp.created == nil {
			return 0 // refused the topic
		}
		defer tp.created.reset()
		return tp.created.appendCount()
	}
}

// Every topic the server publishes: what happens to alice's things reaches her
// and the operator, and not bob (spec §11.2).
func TestAUserReceivesNoEventOfAnothers(t *testing.T) {
	f := newUsersFixture(t)
	s := f.s
	pf := &portForward{taskIDHex: f.his.task}
	ex := &execRun{taskIDHex: f.his.task}
	cases := map[string]struct {
		topic string
		fire  func()
	}{
		"RunnersStatus": {topics.RunnersStatus(), func() {
			e, _ := s.registry.Get(tcid("A"))
			s.taskHandler.OnRunnerUpdated(e)
		}},
		"TasksStatus": {topics.TasksStatus(), func() { s.tasks.OnReadopt(f.his.task, protocol.TaskStatus_Running) }},
		"TaskStatus":  {topics.TaskStatus(f.his.task), func() { s.tasks.OnReadopt(f.his.task, protocol.TaskStatus_Running) }},
		"Notifications": {topics.Notifications(), func() {
			s.taskHandler.OnNotify(f.his.task, protocol.NotifyEvent{Origin: protocol.NotifyOrigin_External})
		}},
		"ConnsStatus": {topics.ConnsStatus(), func() {
			s.onConnEvent(protocol.StatusEventKind_ConnIdentified, s.activeConns[f.aliceAgent.id])
		}},
		"IssuesStatus": {topics.IssuesStatus(), func() { s.taskHandler.Issues.OnChanged(f.his.issue) }},
		"CapsRequestsStatus": {topics.CapsRequestsStatus(), func() {
			s.cfg.CapsRequests.Note(f.his.task, protocol.Capability_Prune, CapsRequestFromRequest, 0, "x", false)
		}},
		"ForwardsStatus": {topics.ForwardsStatus(), func() { s.taskHandler.OnForwardEvent(protocol.StatusEventKind_ForwardRegistered, pf) }},
		"ExecsStatus":    {topics.ExecsStatus(), func() { s.taskHandler.OnExecEvent(protocol.StatusEventKind_ExecStarted, ex) }},
	}
	src, err := os.ReadFile("../topics/topics.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`(?m)^func (\w+)\(`).FindAllSubmatch(src, -1) {
		if _, ok := cases[string(m[1])]; !ok {
			t.Errorf("topics.%s has no case: may one user's event reach another on it?", m[1])
		}
	}
	op := objproto.MustParseConnectionID("ws:127.0.0.1:9171-1")
	recordOperator(s.taskHandler, op)
	for name, c := range cases {
		bob := countEvents(t, s, f.conn(t, f.bob, f.bobKey).id, c.topic)
		bobAgent := countEvents(t, s, f.agentConn(t, f.taskOf(t, f.bob)).id, c.topic)
		alice := countEvents(t, s, f.conn(t, f.alice, f.aliceKey).id, c.topic)
		oper := countEvents(t, s, op, c.topic)
		bob()
		bobAgent()
		alice()
		oper() // what a subscriber is replayed
		c.fire()
		if n, m := bob(), bobAgent(); n != 0 || m != 0 {
			t.Errorf("%s: bob got %d and his agent %d of alice's events", name, n, m)
		}
		if n, m := alice(), oper(); n != 1 || m != 1 {
			t.Errorf("%s: control: alice got %d, the operator %d, want 1 each", name, n, m)
		}
	}
}

// Every pick of a runner for alice's task (spec §11.3): only one that serves
// her, whatever the runner's roots, and the operator's own never reach hers.
func TestATaskIsPlacedOnlyWhereItsOwnerIsServed(t *testing.T) {
	h := newTestHandler(t)
	alice, bob := addUser(t, h, "alice"), addUser(t, h, "bob")
	key := func(b byte) ed25519.PublicKey { return bytes.Repeat([]byte{b}, 32) }
	serves := map[string]servedOwners{
		string(key(1)): {notOperator: true, users: []protocol.TaskID{taskIDFromHex(alice)}},
		string(key(2)): {notOperator: true, users: []protocol.TaskID{taskIDFromHex(bob)}},
		string(key(3)): {}, // enrolled before users existed
	}
	h.Registry.ServesOf = func(k ed25519.PublicKey) servedOwners { return serves[string(k)] }
	now := time.Now()
	for i, name := range []string{"A", "B", "O", "N"} {
		var k ed25519.PublicKey // N registered without an enrolled key
		if i < 3 {
			k = key(byte(i + 1))
		}
		h.Registry.Add(&RunnerEntry{ID: tcid(name), Identity: testRunnerID(name), Hostname: "host-" + name, AllowedRoots: []string{"/r"}, Key: k,
			AgentProfiles: []string{"claude"}, MaxTasks: 8, ActiveTasks: map[string]struct{}{}, ConnectedAt: now, LastTaskActivity: now, Conn: &fakeConn{}})
	}
	anySel := protocol.RunnerSelector{}
	for _, c := range []struct {
		who, creator string
		want         []string
	}{{"alice", alice, []string{"A"}}, {"bob", bob, []string{"B"}}, {"operator", "", []string{"O", "N"}}} {
		want := map[objproto.ConnectionID]bool{}
		for _, n := range c.want {
			want[tcid(n)] = true
		}
		g := authority.Grant{Caps: authority.UserDefaultCaps}
		id := queueBG(t, h.Tasks, "/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), taskIDFromHex(c.creator), "", anySel, nil, g, "claude")
		e, _ := h.Tasks.Get(id)
		check := func(path string, got []RunnerEntry) {
			t.Helper()
			if len(got) != len(c.want) {
				t.Errorf("%s, %s: runners %v, want %v", c.who, path, candidateIDs(got), c.want)
			}
			for _, r := range got {
				if !want[r.ID] {
					t.Errorf("%s, %s: offered runner %s", c.who, path, r.Hostname)
				}
			}
		}
		fresh := h.Tasks.placing("", taskIDFromHex(c.creator)) // a foreground open: no id yet
		check("open", h.Registry.PlacementCandidates("/r", anySel, fresh, "claude"))
		check("queued", h.Registry.PlacementCandidates("/r", anySel, placedOf(e), "claude"))
		check("resume", h.Registry.PlacementCandidates("/r", anySel, h.Tasks.placing(id, protocol.TaskID{}), "claude"))
		check("selected", h.Registry.Selected(anySel, placedOf(e)))
		check("read of an ended task", h.Registry.ReadCandidates(e))
		for _, n := range []string{"A", "B", "O", "N"} {
			setDrain(t, h.Registry, n, true)
		}
		check("drained", h.Registry.DrainedCandidates("/r", anySel, placedOf(e), "claude"))
		for _, n := range []string{"A", "B", "O", "N"} {
			setDrain(t, h.Registry, n, false)
		}
		for _, n := range []string{"A", "B", "O", "N"} { // pinned to one runner
			got := h.Registry.PlacementCandidates("/r", hostSel(t, "host-"+n), fresh, "claude")
			if (len(got) == 1) != want[tcid(n)] {
				t.Errorf("%s, pinned to %s: %v", c.who, n, candidateIDs(got))
			}
		}
		// Tick, the one that starts background tasks and what a schedule creates.
		placed := objproto.ConnectionID{}
		NewScheduler(h.Registry, h.Tasks, func(r objproto.ConnectionID, _ string) error { placed = r; return nil }).Tick()
		if !want[placed] {
			t.Errorf("%s: Tick started the task on %v", c.who, placed)
		}
	}
	// `runner serves` applies to the next placement.
	serves[string(key(1))] = servedOwners{}
	if got := h.Registry.Candidates("/r", anySel, h.Tasks.placing("", taskIDFromHex(alice))); len(got) != 0 {
		t.Errorf("alice is still placed on %v", candidateIDs(got))
	}
}

// The owner is the task's own record, not a walk up the tree (spec §11.4).
func TestTheOwnerSurvivesAPrunedParentAndARestart(t *testing.T) {
	s, path := storeWithWAL(t)
	_, pub := newCredentialKey(t)
	alice, err := s.CreateUser(protocol.OperatorOn(protocol.ClientSurface_Cli), authority.Grant{Caps: authority.UserDefaultCaps}, pub, time.Time{}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	spawn := func(st *TaskStore, creator string) string {
		return st.Create("/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), taskIDFromHex(creator), "",
			protocol.RunnerSelector{}, nil, authority.Grant{Caps: authority.UserDefaultCaps}, "")
	}
	parent := spawn(s, alice)
	child := spawn(s, parent)
	theirs := spawn(s, "")
	s.Finish(parent, 0, nil)
	if n, _, _ := s.PruneByIDs(nil, []string{parent}); n != 1 {
		t.Fatalf("pruned %d, want the parent", n)
	}
	for name, st := range map[string]*TaskStore{"before": s, "after a restart": replayInto(t, path)} {
		if st.OwnerOf(child) != taskIDFromHex(alice) || st.OwnerOf(alice) != taskIDFromHex(alice) || !st.IsUser(alice) {
			t.Errorf("%s: child owner %x, alice's %x, user %v", name, st.OwnerOf(child).Id, st.OwnerOf(alice).Id, st.IsUser(alice))
		}
		if !isZeroOwner(st.OwnerOf(theirs)) {
			t.Errorf("%s: the operator's task has an owner", name)
		}
		if g := spawn(st, child); st.OwnerOf(g) != taskIDFromHex(alice) {
			t.Errorf("%s: a grandchild is not hers", name)
		}
		if removed, _, _ := st.PruneByIDs(nil, []string{alice}); removed != 0 {
			t.Errorf("%s: a prune removed a user", name)
		}
	}
}

// Disabling stops what a timer would start and the credentials she issued; a new
// key brings them back; neither is lost at a restart (spec §11.5).
func TestADisabledUserStartsNothingUntilRekeyed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.log")
	boot := func() *Server {
		s, _ := newFireServer(t, dir)
		if events, _, err := ReadWAL(path); err == nil {
			s.tasks.ReplayEvents(events)
		}
		w, err := OpenWAL(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = w.Close() })
		s.tasks.SetWAL(w)
		return s
	}
	s := boot()
	alice := addUser(t, s.taskHandler, "alice")
	_, credPub := newCredentialKey(t)
	cred, err := s.tasks.CreateCredential(taskIDFromHex(alice), protocol.CallerOf(protocol.CallerKind_Credential), authority.Grant{Caps: protocol.Capability_Spawn}, credPub, time.Now().Add(time.Hour), "ci")
	if err != nil {
		t.Fatal(err)
	}
	mine := fireTestSchedule(1, protocol.ScheduleTaskState_PendingCreate, "")
	mine.Creator, mine.Owner = alice, taskIDFromHex(alice)
	putSchedule(t, s, mine)
	theirs := fireTestSchedule(2, protocol.ScheduleTaskState_PendingCreate, "")
	putSchedule(t, s, theirs)

	live := func(s *Server) bool { return s.tasks.OwnerLive(s.tasks.OwnerOf(cred)) }
	s.tasks.Cancel(alice, protocol.EndReason_Cancelled, protocol.TaskID{})
	for _, stage := range []string{"disabled", "disabled, after a restart"} {
		if stage != "disabled" {
			s = boot()
		}
		if got := s.fireSchedule(mine.ID, mine.NextAt, false); got != protocol.ScheduleOutcome_SkippedOwnerDisabled {
			t.Errorf("%s: alice's schedule: %v, want skipped_owner_disabled", stage, got)
		}
		if after := getSched(t, s, mine.ID); after.State != protocol.ScheduleTaskState_PendingCreate {
			t.Errorf("%s: her schedule made a task", stage)
		}
		if live(s) {
			t.Errorf("%s: the credential she issued is live", stage)
		}
		wantCredentialState(t, s.tasks, cred, credPub, false)
	}
	if got := s.fireSchedule(theirs.ID, theirs.NextAt, false); got != protocol.ScheduleOutcome_Fired {
		t.Errorf("control: the operator's schedule: %v", got)
	}

	_, pub := newCredentialKey(t)
	if _, err := s.tasks.RekeyCredential(gate.TestPermit[gate.Rekey](alice, 0), alice, pub, time.Time{}, nil, AuthorityWrite{}); err != nil {
		t.Fatal(err)
	}
	s = boot()
	wantCredentialState(t, s.tasks, cred, credPub, true)
	wantCredentialState(t, s.tasks, alice, pub, true)
	if got := s.fireSchedule(mine.ID, mine.NextAt, false); got != protocol.ScheduleOutcome_Fired {
		t.Fatalf("after a re-key: %v, want fired", got)
	}
	if id := getSched(t, s, mine.ID).TaskID; s.tasks.OwnerOf(id) != taskIDFromHex(alice) {
		t.Error("the task her schedule made is not hers")
	}
}

func wantCredentialState(t *testing.T, s *TaskStore, id string, pub [32]byte, live bool) {
	t.Helper()
	got, st, ok := s.CredentialLive(id, time.Now())
	if !ok || got != pub || (st == CredentialLive) != live {
		t.Errorf("credential %s: %v (known %v, its key %v), want live=%v", id[:8], st, ok, got == pub, live)
	}
}

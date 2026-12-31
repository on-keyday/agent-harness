package server

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// Two users on one server (docs/superpowers/specs/2026-12-29-users-design.md
// §11.1): what one may learn of, or do to, what is the other's. The oracle needs
// no per-kind expectation: bob naming alice's object must get, byte for byte,
// the answer he gets for an object nobody has.

// userObjects is one of everything a request can name, all one user's.
type userObjects struct {
	task      string
	ended     string
	pruned    string
	schedule  string
	issue     string
	archived  string
	exec      uint64
	forward   uint64
	watcher   uint64
	topic     string
	workspace string
	seq       uint64 // a message on topic
}

const usersMark = "xmarkx" // in every text of a user's objects

const workspaceBodyID = 11 // the stream a push's text is on

// statedTransport has a state to report, which is what makes a trsf row.
type statedTransport struct{ recordingTransport }

func (statedTransport) GetInternalState() *trsf.InternalState { return &trsf.InternalState{} }

type usersFixture struct {
	s          *Server
	alice, bob string // the users
	aliceKey   [32]byte
	bobKey     [32]byte
	his        userObjects // alice's
	nobody     userObjects // ids of nothing
	aliceAgent *fakeConn   // his.task's own connection, subscribed to his.topic
	board      map[objproto.ConnectionID]*agentboard.ConnState
}

func (f *usersFixture) boardState(cid objproto.ConnectionID) *agentboard.ConnState {
	return f.board[cid]
}

var usersPort = 30000

func (f *usersFixture) conn(t *testing.T, taskHex string, key [32]byte) *fakeConn {
	t.Helper()
	usersPort++
	c := recordCredentialConn(t, f.s.taskHandler, taskIDFromHex(taskHex), key, usersPort)
	c.autoSendStreams = true
	return c
}

func (f *usersFixture) agentConn(t *testing.T, taskHex string) *fakeConn {
	t.Helper()
	usersPort++
	cid := fmt.Sprintf("ws:127.0.0.1:%d-1", usersPort)
	recordAgent(f.s, cid, taskIDFromHex(taskHex))
	c := &fakeConn{id: objproto.MustParseConnectionID(cid), autoSendStreams: true}
	boardRegisterTask(f.s.Board, testRunnerID("r-"+taskHex[:8]), taskHex, [16]byte{1}, "", agentboard.NewConversation)
	f.board[c.id] = f.s.Board.Attach(testRunnerID("r-"+taskHex[:8]), taskIDFromHex(taskHex), "h", "")
	return c
}

func newUsersFixture(t *testing.T) *usersFixture {
	t.Helper()
	dir := t.TempDir()
	issues, err := LoadIssueStore(filepath.Join(dir, "issues.json"))
	if err != nil {
		t.Fatal(err)
	}
	scheds, err := LoadScheduleStore("")
	if err != nil {
		t.Fatal(err)
	}
	hers, his := ed25519.PublicKey(bytes.Repeat([]byte{1}, 32)), ed25519.PublicKey(bytes.Repeat([]byte{2}, 32))
	keys, err := LoadRunnerKeyStore("", []RunnerKeyRecord{{Key: hers, Label: usersMark}, {Key: his, Label: "bobs"}})
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{Issues: issues, Schedules: scheds, DataDir: dir, RunnerKeys: keys})
	s.SetBoard(newTestBoard(t))
	s.taskHandler.Sched.Ready = func() bool { return true }
	s.taskHandler.Issues.Ready = func() bool { return true }
	wal, err := OpenWAL(filepath.Join(dir, "events.log")) // what restore reads
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wal.Close() })
	s.tasks.SetWAL(wal)
	f := &usersFixture{s: s, board: map[objproto.ConnectionID]*agentboard.ConnState{}}
	s.taskHandler.BoardConnState = f.boardState
	add := func(name string) (string, [32]byte) {
		_, pub := newCredentialKey(t)
		id, err := s.tasks.CreateUser(protocol.OperatorOn(protocol.ClientSurface_Cli),
			authority.Grant{Caps: authority.UserDefaultCaps, DelegateCaps: authority.UserDefaultCaps}, pub, time.Time{}, name)
		if err != nil {
			t.Fatal(err)
		}
		return id, pub
	}
	f.alice, f.aliceKey = add("alice")
	f.bob, f.bobKey = add("bob")

	for user, r := range map[string]*RunnerEntry{
		f.alice: {ID: tcid("A"), Identity: testRunnerID("alice-runner"), Hostname: usersMark, Key: hers},
		f.bob:   {ID: tcid("B"), Identity: testRunnerID("bob-runner"), Hostname: "bobs", Key: his},
	} {
		if err := keys.SetServes(r.Key, servedOwners{notOperator: true, users: []protocol.TaskID{taskIDFromHex(user)}}); err != nil {
			t.Fatal(err)
		}
		r.AllowedRoots, r.MaxTasks, r.ActiveTasks, r.Conn = []string{"/r"}, 4, map[string]struct{}{}, &fakeConn{}
		s.registry.Add(r)
	}

	o := &f.his
	o.task = f.taskOf(t, f.alice)
	s.tasks.Assign(o.task, testRunnerID("alice-runner"), RunnerHost{}, "/wt", nil, false)
	o.ended = f.taskOf(t, f.alice)
	s.tasks.Assign(o.ended, testRunnerID("alice-runner"), RunnerHost{}, "/wt2", nil, false)
	s.tasks.Finish(o.ended, 0, nil)
	sc := fireTestSchedule(1, protocol.ScheduleTaskState_Bound, o.task)
	sc.ID = hex.EncodeToString(bytes.Repeat([]byte{0x5c}, 16))
	sc.Prompt, sc.Creator, sc.Owner = usersMark, f.alice, taskIDFromHex(f.alice)
	if err := scheds.Put(sc); err != nil {
		t.Fatal(err)
	}
	o.schedule = sc.ID
	o.issue = putIssue(t, s, Issue{Title: usersMark, Filer: f.alice})
	o.archived = putIssue(t, s, Issue{Title: usersMark, Filer: f.alice, State: protocol.IssueState_Closed, CloseReason: protocol.IssueCloseReason_Dropped})
	if err := issues.Archive(o.archived, func(Issue) bool { return true }); err != nil {
		t.Fatal(err)
	}
	o.exec = s.taskHandler.execs().add(&execRun{taskIDHex: o.task, argv: []string{usersMark}, control: newRecordingBidiStream(1)})
	o.forward = s.taskHandler.pforwards().add(&portForward{direction: protocol.PortForwardDirection_Local, taskIDHex: o.task})
	o.watcher = s.taskHandler.idleWatchers().add(&idleWatcher{taskIDHex: o.task, requester: gate.TaskIdentity(taskIDFromHex(f.alice), f.aliceKey), topic: usersMark, threshold: time.Second, stop: make(chan struct{})})
	o.topic = "chat." + o.task[:8]
	w, err := s.taskHandler.Records.OpenRun(o.task, 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close(time.Now()) })
	s.cfg.CapsRequests.Note(o.task, protocol.Capability_Notify, CapsRequestFromRequest, 0, usersMark, false)
	own := f.agentConn(t, o.task)
	s.activeConns[own.id] = streamingConn{Connection: &fakeRawConn{cid: own.id}, connectedSince: time.Now(), trans: &statedTransport{}}
	f.aliceAgent = own
	if err := s.Board.Subscribe(f.board[own.id], o.topic); err != nil {
		t.Fatal(err)
	}
	if o.seq, _, err = s.Board.Send(o.topic, []byte(usersMark), testRunnerID("alice-runner"), taskIDFromHex(o.task), "h", "", 0); err != nil {
		t.Fatal(err)
	}
	mux := NewSessionMux(t.Context(), o.task, protocol.TaskKind_Interactive, newFakeStream(t), NewRingBuffer(256), SessionHooks{})
	s.taskHandler.Sessions.Add(o.task, mux)
	o.pruned = f.taskOf(t, f.alice)
	s.tasks.Finish(o.pruned, 0, nil)
	s.tasks.PruneByIDs(nil, []string{o.pruned})

	o.workspace = usersMark
	if _, err := s.cfg.Workspaces.Push(taskIDFromHex(f.alice), o.workspace, wsText(o.workspace, o.task), 0, false, f.alice); err != nil {
		t.Fatal(err)
	}

	none := hex.EncodeToString(bytes.Repeat([]byte{0xab}, 16))
	f.nobody = userObjects{task: none, ended: none, pruned: none, schedule: none, issue: none, archived: none,
		exec: 1 << 40, forward: 1 << 40, watcher: 1 << 40, topic: "chat." + none[:8], workspace: "nobodys", seq: 1 << 50}
	return f
}

// taskOf is a queued task the user started, holding what a user's may.
func (f *usersFixture) taskOf(t *testing.T, user string) string {
	t.Helper()
	return f.s.tasks.Create("/r", usersMark, protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), taskIDFromHex(user), "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: authority.UserDefaultCaps, DelegateCaps: authority.UserDefaultCaps}, "claude")
}

// objectOf picks what a kind's id field names.
type objectOf func(o userObjects) any

func taskObj(o userObjects) any      { return o.task }
func endedObj(o userObjects) any     { return o.ended }
func prunedObj(o userObjects) any    { return o.pruned }
func scheduleObj(o userObjects) any  { return o.schedule }
func issueObj(o userObjects) any     { return o.issue }
func archivedObj(o userObjects) any  { return o.archived }
func execObj(o userObjects) any      { return o.exec }
func forwardObj(o userObjects) any   { return o.forward }
func watcherObj(o userObjects) any   { return o.watcher }
func topicObj(o userObjects) any     { return o.topic }
func seqObj(o userObjects) any       { return o.seq }
func workspaceObj(o userObjects) any { return o.workspace }

type reachClass uint8

const (
	// names: the request names one object.
	names reachClass = iota + 1
	// lists: the answer is rows; none may be the other's.
	lists
	// operatorsOnly: needs a bit no user can hold, or to be the operator.
	operatorsOnly
	// ownOnly: acts on the caller itself, or creates something of the
	// caller's; the request has nowhere to name anybody else's.
	ownOnly
)

type reachCase struct {
	class reachClass
	obj   objectOf
	// field is the body field the id goes in ("" = found by pointBodyAt's
	// TaskId / Ref.TaskId).
	field string
	// asAgent: the caller is a task of the user, not the user's own login
	// (the agent side of the board answers tasks only).
	asAgent bool
	// sameForOwner: why the owner's own answer cannot differ from an unknown
	// object's here; "" means it must.
	sameForOwner string
}

var reachCases = map[protocol.TaskControlKind]reachCase{
	protocol.TaskControlKind_Cancel:              {class: names, obj: taskObj},
	protocol.TaskControlKind_OpenFileTransfer:    {class: names, obj: taskObj},
	protocol.TaskControlKind_ListFiles:           {class: names, obj: taskObj},
	protocol.TaskControlKind_GitQuery:            {class: names, obj: taskObj},
	protocol.TaskControlKind_AttachSession:       {class: names, obj: taskObj},
	protocol.TaskControlKind_ProgressClear:       {class: names, obj: taskObj},
	protocol.TaskControlKind_SessionMode:         {class: names, obj: taskObj},
	protocol.TaskControlKind_TranscriptList:      {class: names, obj: taskObj},
	protocol.TaskControlKind_TranscriptGet:       {class: names, obj: taskObj},
	protocol.TaskControlKind_TranscriptMessages:  {class: names, obj: taskObj},
	protocol.TaskControlKind_TranscriptTiming:    {class: names, obj: taskObj},
	protocol.TaskControlKind_TranscriptUsage:     {class: names, obj: taskObj},
	protocol.TaskControlKind_RecordGet:           {class: names, obj: taskObj},
	protocol.TaskControlKind_RecordDelete:        {class: names, obj: taskObj},
	protocol.TaskControlKind_RecordKeep:          {class: names, obj: taskObj},
	protocol.TaskControlKind_RecordSwitch:        {class: names, obj: taskObj},
	protocol.TaskControlKind_OpenExecRun:         {class: names, obj: taskObj},
	protocol.TaskControlKind_OpenPortForward:     {class: names, obj: taskObj},
	protocol.TaskControlKind_RegisterPortForward: {class: names, obj: taskObj},
	protocol.TaskControlKind_AwaitIdle:           {class: names, obj: taskObj},
	protocol.TaskControlKind_AwaitProgress:       {class: names, obj: taskObj},
	protocol.TaskControlKind_SetCaps:             {class: names, obj: taskObj},
	protocol.TaskControlKind_SetParent:           {class: names, obj: taskObj},
	protocol.TaskControlKind_TaskRename:          {class: names, obj: taskObj},
	protocol.TaskControlKind_CredentialRekey:     {class: names, obj: taskObj},
	protocol.TaskControlKind_CapsRequestDecide:   {class: names, obj: taskObj},
	protocol.TaskControlKind_PruneTasks:          {class: names, obj: endedObj, field: "TaskIds"},
	protocol.TaskControlKind_RestoreTasks:        {class: names, obj: prunedObj, field: "TaskIds"},
	protocol.TaskControlKind_OpenInteractive:     {class: names, obj: endedObj, field: "ResumeTaskId"},
	protocol.TaskControlKind_BoardMembership:     {class: names, obj: taskObj, field: "Task"},

	protocol.TaskControlKind_ExecRunKill:     {class: names, obj: execObj, field: "ExecId"},
	protocol.TaskControlKind_OpenExecTap:     {class: names, obj: execObj, field: "ExecId"},
	protocol.TaskControlKind_KillPortForward: {class: names, obj: forwardObj, field: "ForwardId"},
	protocol.TaskControlKind_OpenForwardTap:  {class: names, obj: forwardObj, field: "ForwardId"},
	protocol.TaskControlKind_AwaitKill:       {class: names, obj: watcherObj, field: "WatcherId"},

	protocol.TaskControlKind_ScheduleCreate: {class: names, obj: taskObj, field: "Spec"},
	protocol.TaskControlKind_ScheduleEdit:   {class: names, obj: scheduleObj, field: "Id"},
	protocol.TaskControlKind_ScheduleDelete: {class: names, obj: scheduleObj, field: "Id"},
	protocol.TaskControlKind_ScheduleRun:    {class: names, obj: scheduleObj, field: "Id"},
	protocol.TaskControlKind_ScheduleShow:   {class: names, obj: scheduleObj, field: "Id"},

	protocol.TaskControlKind_IssueEdit:      {class: names, obj: issueObj, field: "Id"},
	protocol.TaskControlKind_IssuePropose:   {class: names, obj: issueObj, field: "Id"},
	protocol.TaskControlKind_IssueDecide:    {class: names, obj: issueObj, field: "Id"},
	protocol.TaskControlKind_IssueClose:     {class: names, obj: issueObj, field: "Id"},
	protocol.TaskControlKind_IssueReopen:    {class: names, obj: issueObj, field: "Id"},
	protocol.TaskControlKind_IssueRm:        {class: names, obj: issueObj, field: "Id"},
	protocol.TaskControlKind_IssueArchive:   {class: names, obj: issueObj, field: "Id"},
	protocol.TaskControlKind_IssueUnarchive: {class: names, obj: archivedObj, field: "Id"},
	protocol.TaskControlKind_IssueShow:      {class: names, obj: issueObj, field: "Id"},
	protocol.TaskControlKind_IssueLanded:    {class: names, obj: issueObj, field: "Id"},

	protocol.TaskControlKind_AgentSend:         {class: names, obj: topicObj, field: "Topic", asAgent: true},
	protocol.TaskControlKind_AgentSubscribe:    {class: names, obj: topicObj, field: "Pattern", asAgent: true},
	protocol.TaskControlKind_AgentWait:         {class: names, obj: topicObj, field: "Pattern", asAgent: true},
	protocol.TaskControlKind_AgentReadPage:     {class: names, obj: topicObj, field: "Topic", asAgent: true},
	protocol.TaskControlKind_AgentListRetained: {class: names, obj: topicObj, field: "Topic", asAgent: true},
	protocol.TaskControlKind_AgentArchives:     {class: names, obj: topicObj, field: "Topic", asAgent: true},

	protocol.TaskControlKind_AgentReadSeq: {class: names, obj: seqObj, field: "Seq", asAgent: true},
	protocol.TaskControlKind_AgentRetract: {class: names, obj: seqObj, field: "Seq", asAgent: true},

	protocol.TaskControlKind_List:             {class: lists},
	protocol.TaskControlKind_ListConns:        {class: lists},
	protocol.TaskControlKind_ExecRunList:      {class: lists},
	protocol.TaskControlKind_AwaitList:        {class: lists},
	protocol.TaskControlKind_ListPortForwards: {class: lists},
	protocol.TaskControlKind_RecordList:       {class: lists},
	protocol.TaskControlKind_ScheduleList:     {class: lists},
	protocol.TaskControlKind_IssueList:        {class: lists},
	protocol.TaskControlKind_IssueStats:       {class: lists},
	protocol.TaskControlKind_CapsRequestList:  {class: lists},
	protocol.TaskControlKind_TrsfState:        {class: lists},
	protocol.TaskControlKind_ActionList:       {class: lists, sameForOwner: "definitions are the server's; stage 2 narrows them"},
	protocol.TaskControlKind_RunnerKeys:       {class: operatorsOnly},

	protocol.TaskControlKind_BoardTopics:        {class: operatorsOnly},
	protocol.TaskControlKind_BoardRead:          {class: operatorsOnly},
	protocol.TaskControlKind_BoardPurge:         {class: operatorsOnly},
	protocol.TaskControlKind_BoardRetract:       {class: operatorsOnly},
	protocol.TaskControlKind_BoardSubscribers:   {class: operatorsOnly},
	protocol.TaskControlKind_BoardSend:          {class: operatorsOnly},
	protocol.TaskControlKind_BoardWake:          {class: operatorsOnly},
	protocol.TaskControlKind_BoardRetain:        {class: operatorsOnly},
	protocol.TaskControlKind_BoardFlush:         {class: operatorsOnly},
	protocol.TaskControlKind_BoardArchive:       {class: operatorsOnly},
	protocol.TaskControlKind_BoardArchives:      {class: operatorsOnly},
	protocol.TaskControlKind_BoardArchiveRead:   {class: operatorsOnly},
	protocol.TaskControlKind_BoardContactsClear: {class: operatorsOnly},
	protocol.TaskControlKind_BoardArchivePurge:  {class: operatorsOnly},
	protocol.TaskControlKind_RunnerEnroll:       {class: operatorsOnly},
	protocol.TaskControlKind_RunnerUnenroll:     {class: operatorsOnly},
	protocol.TaskControlKind_RunnerDialAdd:      {class: operatorsOnly},
	protocol.TaskControlKind_RunnerDialList:     {class: operatorsOnly},
	protocol.TaskControlKind_RunnerDialRemove:   {class: operatorsOnly},
	protocol.TaskControlKind_RunnerKick:         {class: operatorsOnly},
	protocol.TaskControlKind_RunnerServes:       {class: operatorsOnly},
	protocol.TaskControlKind_RunnerDrain:        {class: operatorsOnly},
	protocol.TaskControlKind_OidcShow:           {class: operatorsOnly},
	protocol.TaskControlKind_OidcSet:            {class: operatorsOnly},
	protocol.TaskControlKind_OidcProviderSet:    {class: operatorsOnly},
	protocol.TaskControlKind_OidcProviderRm:     {class: operatorsOnly},
	protocol.TaskControlKind_UserInvite:         {class: operatorsOnly},
	protocol.TaskControlKind_UserUnlink:         {class: operatorsOnly},
	protocol.TaskControlKind_UserEnable:         {class: operatorsOnly},
	protocol.TaskControlKind_UserExpiry:         {class: operatorsOnly},
	protocol.TaskControlKind_UserLogins:         {class: ownOnly},
	protocol.TaskControlKind_UserLoginEnd:       {class: ownOnly},
	protocol.TaskControlKind_RunnerUpdate:       {class: operatorsOnly},
	protocol.TaskControlKind_RunnerMaint:        {class: operatorsOnly},
	protocol.TaskControlKind_RunnerRootsEdit:    {class: operatorsOnly},
	protocol.TaskControlKind_ServerMaint:        {class: operatorsOnly},
	protocol.TaskControlKind_HostLog:            {class: operatorsOnly},
	protocol.TaskControlKind_DialRunner:         {class: operatorsOnly},
	protocol.TaskControlKind_ActionPut:          {class: operatorsOnly},
	protocol.TaskControlKind_ActionRemove:       {class: operatorsOnly},
	protocol.TaskControlKind_WorkspacePush:      {class: names, obj: workspaceObj, field: "Name"},
	protocol.TaskControlKind_WorkspacePull:      {class: names, obj: workspaceObj, field: "Name"},
	protocol.TaskControlKind_WorkspaceList:      {class: lists},
	protocol.TaskControlKind_WorkspaceRm:        {class: names, obj: workspaceObj, field: "Name"},
	protocol.TaskControlKind_WorkspaceRename:    {class: names, obj: workspaceObj, field: "Name"},

	protocol.TaskControlKind_PrepareDirect:          {class: names, obj: taskObj, sameForOwner: ""},
	protocol.TaskControlKind_RunnerReach:            {class: ownOnly},
	protocol.TaskControlKind_DirectOutcome:          {class: ownOnly},
	protocol.TaskControlKind_Notify:                 {class: ownOnly},
	protocol.TaskControlKind_Whoami:                 {class: ownOnly},
	protocol.TaskControlKind_ProgressSet:            {class: ownOnly},
	protocol.TaskControlKind_LifecycleSet:           {class: ownOnly},
	protocol.TaskControlKind_CapsRequest:            {class: ownOnly},
	protocol.TaskControlKind_CredentialIssue:        {class: ownOnly},
	protocol.TaskControlKind_IssueNew:               {class: ownOnly},
	protocol.TaskControlKind_AgentUnsubscribe:       {class: ownOnly},
	protocol.TaskControlKind_AgentListContacts:      {class: ownOnly},
	protocol.TaskControlKind_AgentListSubscriptions: {class: ownOnly},
	protocol.TaskControlKind_AgentInbox:             {class: ownOnly},
	protocol.TaskControlKind_AgentInboxAdvance:      {class: ownOnly},
	protocol.TaskControlKind_AgentArchiveRead:       {class: ownOnly},
}

// setField writes id into the body's field, in the form the field has.
func setField(t *testing.T, body reflect.Value, field string, id any) {
	t.Helper()
	// withBodyPointed tries the bodies of the kinds before this one too; the
	// owner's control answer fails when the right one was never pointed.
	if !body.FieldByName(field).IsValid() {
		return
	}
	call := func(name string, v any) {
		body.Addr().MethodByName(name).Call([]reflect.Value{reflect.ValueOf(v)})
	}
	switch v := id.(type) {
	case uint64:
		if f := body.FieldByName(field); f.Kind() == reflect.Uint64 {
			f.SetUint(v)
		}
	case string:
		f := body.FieldByName(field)
		switch {
		case field == "TaskIds":
			call("SetTaskIds", []protocol.TaskID{taskIDFromHex(v)})
		case field == "Name":
			// Other kinds have a Name of another form.
			if m := body.Addr().MethodByName("SetName"); m.IsValid() {
				m.Call([]reflect.Value{reflect.ValueOf([]byte(v))})
			}
		case field == "Topic" || field == "Pattern":
			call("Set"+field, []byte(v))
		case field == "Spec":
			sp := createSpec()
			sp.SetTaskPresent(true)
			sp.SetTaskId(taskIDFromHex(v))
			f.Set(reflect.ValueOf(*sp))
		case f.Type() == reflect.TypeOf(protocol.TaskID{}):
			f.Set(reflect.ValueOf(taskIDFromHex(v)))
		case f.Type() == reflect.TypeOf(protocol.ScheduleID{}):
			f.Set(reflect.ValueOf(scheduleIDFromHex(v)))
		case f.Type() == reflect.TypeOf(protocol.IssueID{}):
			f.Set(reflect.ValueOf(issueIDFromHex(v)))
		}
	}
}

func (f *usersFixture) ask(t *testing.T, conn *fakeConn, k protocol.TaskControlKind, c reachCase, id any) (string, bool) {
	t.Helper()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: k, RequestId: 9}}
	req = withBodyPointed(t, req, func(body reflect.Value) {
		if c.class != names {
			return
		}
		if c.field == "" {
			pointBodyAt(body, taskIDFromHex(id.(string)))
			return
		}
		setField(t, body, c.field, id)
	})
	if b := req.AgentReadPage(); b != nil {
		b.Limit = 10
	}
	if b := req.IssuePropose(); b != nil {
		b.BodyStreamId = issueBodyID
	}
	if b := req.IssueEdit(); b != nil {
		b.BodyStreamId = issueBodyID
	}
	var pushed protocol.WorkspaceText
	if b := req.WorkspacePush(); b != nil {
		// A rev nobody's copy has: refused, and with the copy when the caller
		// has one of that name.
		b.BodyStreamId, b.ExpectedRev = workspaceBodyID, 1<<40
		name, _ := id.(string)
		pushed.SetText([]byte(wsText(name)))
	}
	if b := req.WorkspaceRename(); b != nil {
		b.SetNewName([]byte("renamed"))
	}
	conn.sentMu.Lock()
	conn.sent = nil
	conn.sentMu.Unlock()
	conn.sendStreams = nil // the fake numbers its streams by how many it made
	text := issueBody("t", "b", "", "")
	if k == protocol.TaskControlKind_IssuePropose || k == protocol.TaskControlKind_IssueDecide {
		text = issueBody("", "", "", "x")
	}
	streams := map[trsf.StreamID]trsf.ReceiveStream{7: &fakeRecv{data: []byte("x")},
		issueBodyID: &fakeRecv{data: text.MustAppend(nil)}, workspaceBodyID: &fakeRecv{data: pushed.MustAppend(nil)}}
	f.s.taskHandler.Handle(gcConn{fakeConn: conn, streams: streams}, encodeTaskControlRequest(t, req))
	if k == protocol.TaskControlKind_AwaitProgress || k == protocol.TaskControlKind_AwaitIdle {
		// A refusal is sent before Handle returns; an armed await is silent.
		if len(conn.Sent()) == 0 {
			return "", false
		}
	}
	resp, ok := awaitResponse(t, conn)
	if !ok {
		return "", false
	}
	raw := resp.MustAppend(nil)
	for _, s := range conn.sendStreams {
		select {
		case <-s.done:
			raw = append(raw, s.bytes...)
		case <-time.After(2 * time.Second):
			t.Fatalf("%v: an answer's stream did not end", k)
		}
	}
	// An echo of the id asked for is no information.
	if h, isHex := id.(string); isHex && len(h) == 32 {
		b, _ := hex.DecodeString(h)
		raw = bytes.ReplaceAll(raw, b, make([]byte, 16))
		raw = bytes.ReplaceAll(raw, []byte(h), []byte("ID"))
		raw = bytes.ReplaceAll(raw, []byte(h[:8]), []byte("ID8"))
	} else if isHex && h != "" {
		raw = bytes.ReplaceAll(raw, []byte(h), []byte("TOPIC"))
	}
	return string(raw), true
}

func TestAUserLearnsNothingOfAnothersObjects(t *testing.T) {
	for k, c := range reachCases {
		if c.class != names {
			continue
		}
		t.Run(k.String(), func(t *testing.T) {
			f := newUsersFixture(t)
			callers := func(user string, key [32]byte) map[string]*fakeConn {
				agent := f.taskOf(t, user)
				out := map[string]*fakeConn{"agent": f.agentConn(t, agent)}
				if !c.asAgent {
					out["login"] = f.conn(t, user, key)
				}
				return out
			}
			for who, conn := range callers(f.bob, f.bobKey) {
				none, ok1 := f.ask(t, conn, k, c, c.obj(f.nobody))
				got, ok2 := f.ask(t, conn, k, c, c.obj(f.his))
				if !ok1 || !ok2 {
					t.Fatalf("bob's %s: no answer (unknown %v, alice's %v)", who, ok1, ok2)
				}
				if none != got {
					t.Errorf("bob's %s can tell alice's from nobody's:\n unknown %q\n alice's %q", who, none, got)
				}
			}
			// The control: the same request from alice is about something.
			who, key := f.alice, f.aliceKey
			var conn *fakeConn
			if c.asAgent {
				conn = f.aliceAgent
			} else {
				conn = f.conn(t, who, key)
			}
			none, _ := f.ask(t, conn, k, c, c.obj(f.nobody))
			got, ok := f.ask(t, conn, k, c, c.obj(f.his))
			if !ok {
				return // accepted: an await answers when it fires
			}
			if (none == got) != (c.sameForOwner != "") {
				t.Errorf("alice's answer for her own object equals an unknown one's: %v, want %v\n %q", none == got, c.sameForOwner != "", got)
			}
		})
	}
}

func TestAUsersListingsHoldNothingOfAnothers(t *testing.T) {
	for k, c := range reachCases {
		if c.class != lists {
			continue
		}
		t.Run(k.String(), func(t *testing.T) {
			f := newUsersFixture(t)
			_ = f.agentConn(t, f.his.task)
			leaks := func(raw string) (out []string) {
				for _, id := range []string{f.alice, f.his.task, f.his.ended, f.his.schedule, f.his.issue} {
					b, _ := hex.DecodeString(id)
					if bytes.Contains([]byte(raw), b) || bytes.Contains([]byte(raw), []byte(id)) {
						out = append(out, id)
					}
				}
				if bytes.Contains([]byte(raw), []byte(usersMark)) {
					out = append(out, usersMark)
				}
				return out
			}
			got, ok := f.ask(t, f.conn(t, f.bob, f.bobKey), k, c, "")
			if !ok {
				t.Fatal("bob: no answer")
			}
			if l := leaks(got); len(l) != 0 {
				t.Errorf("bob's list holds alice's %v", l)
			}
			got, _ = f.ask(t, f.conn(t, f.alice, f.aliceKey), k, c, "")
			if (len(leaks(got)) == 0) != (c.sameForOwner != "") {
				t.Errorf("alice's own list: her objects found %v, want them: %v", leaks(got), c.sameForOwner == "")
			}
		})
	}
}

// Every kind the server routes is in the table, so a new one cannot reach a
// user's connection without somebody deciding what it may tell them.
func TestEveryRequestKindHasAUserReachCase(t *testing.T) {
	routes := newTestHandler(t).routes()
	for k := range routes {
		if _, ok := reachCases[k]; !ok {
			t.Errorf("%v has no case: what may one user learn of, or do to, another's through it?", k)
		}
	}
	for k := range reachCases {
		if _, ok := routes[k]; !ok {
			t.Errorf("%v is not routed", k)
		}
	}
}

// The bits behind these kinds act on something no owner has (spec §4.2): a user
// is refused by the bit's name, or for not being the operator; the operator is not.
func TestAUserIsRefusedWhatIsTheOperators(t *testing.T) {
	f := newUsersFixture(t)
	bob := f.conn(t, f.bob, f.bobKey)
	usersPort++
	op := &fakeConn{id: objproto.MustParseConnectionID(fmt.Sprintf("ws:127.0.0.1:%d-1", usersPort)), autoSendStreams: true}
	recordOperator(f.s.taskHandler, op.id)
	denied := func(raw string) bool {
		if raw == "" {
			return false
		}
		switch k := protocol.TaskControlKind(raw[0]); k {
		case protocol.TaskControlKind_PermissionDenied:
			return true
		case protocol.TaskControlKind_OidcShow, protocol.TaskControlKind_OidcSet, protocol.TaskControlKind_OidcProviderSet, protocol.TaskControlKind_OidcProviderRm:
			return protocol.OIDCStatus(raw[5]) == protocol.OIDCStatus_OperatorOnly
		case protocol.TaskControlKind_UserInvite, protocol.TaskControlKind_UserUnlink, protocol.TaskControlKind_UserEnable, protocol.TaskControlKind_UserExpiry:
			return protocol.UserLoginStatus(raw[5]) == protocol.UserLoginStatus_OperatorOnly
		}
		return false
	}
	// What the page draws as unavailable to a user is what the server refuses.
	refused := authority.Refused(authority.UserDefaultCaps)
	for k, c := range reachCases {
		if c.class != operatorsOnly {
			if r, ok := refused[k.String()]; ok {
				t.Errorf("%v: authority.Refused says %+v, so a page withholds what a user may do", k, r)
			}
			continue
		}
		if _, ok := refused[k.String()]; !ok {
			t.Errorf("%v: authority.Refused leaves it out, so a page offers it", k)
		}
		if raw, ok := f.ask(t, bob, k, c, ""); !ok || !denied(raw) {
			t.Errorf("%v: bob got %q (answered %v), want permission_denied", k, raw, ok)
		}
		if k == protocol.TaskControlKind_DialRunner {
			continue // the operator's dials
		}
		if raw, ok := f.ask(t, op, k, c, ""); !ok || denied(raw) {
			t.Errorf("%v: the operator got %q (answered %v), want no denial", k, raw, ok)
		}
	}
}

package authority

import (
	"reflect"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// lastKind is the highest TaskControlKind the protocol defines. The test below
// fails when a kind is added past it, so the bound cannot go stale silently.
const lastKind = protocol.TaskControlKind_DirectOutcome

func reqOf(k protocol.TaskControlKind) *protocol.TaskControlRequest {
	return &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: k}}
}

func TestEveryKindIsClassified(t *testing.T) {
	if s := (lastKind + 1).String(); s != "TaskControlKind(143)" {
		t.Fatalf("kind %d is now %q: a kind was added past lastKind; classify it in RequestNeed and move lastKind", lastKind+1, s)
	}
	for k := protocol.TaskControlKind(0); k <= lastKind; k++ {
		if got := RequestNeed(reqOf(k)).Class; got == NeedUnclassified {
			t.Errorf("%v: RequestNeed does not classify it", k)
		}
	}
}

// The kinds whose whole decision is the central map: no request field, lookup
// or identity adds anything (spec §9, MAP rows).
var pureMapKinds = []protocol.TaskControlKind{
	protocol.TaskControlKind_Cancel,
	protocol.TaskControlKind_PruneTasks,
	protocol.TaskControlKind_RestoreTasks,
	protocol.TaskControlKind_DialRunner,
	protocol.TaskControlKind_Notify,
	protocol.TaskControlKind_HostLog,
	protocol.TaskControlKind_BoardTopics,
	protocol.TaskControlKind_BoardRead,
	protocol.TaskControlKind_BoardPurge,
	protocol.TaskControlKind_GitQuery,
	protocol.TaskControlKind_BoardSubscribers,
	protocol.TaskControlKind_BoardRetract,
	protocol.TaskControlKind_OpenForwardTap,
	protocol.TaskControlKind_BoardSend,
	protocol.TaskControlKind_BoardWake,
	protocol.TaskControlKind_OpenExecTap,
	protocol.TaskControlKind_BoardContactsClear,
	protocol.TaskControlKind_ProgressClear,
	protocol.TaskControlKind_RunnerEnroll,
	protocol.TaskControlKind_RunnerUnenroll,
	protocol.TaskControlKind_RunnerKeys,
	protocol.TaskControlKind_BoardArchives,
	protocol.TaskControlKind_BoardArchiveRead,
	protocol.TaskControlKind_BoardArchivePurge,
	protocol.TaskControlKind_RunnerDialAdd,
	protocol.TaskControlKind_RunnerDialList,
	protocol.TaskControlKind_RunnerDialRemove,
	protocol.TaskControlKind_RunnerKick,
	protocol.TaskControlKind_RunnerDrain,
	protocol.TaskControlKind_RunnerServes,
	protocol.TaskControlKind_RecordList,
	protocol.TaskControlKind_RecordGet,
	protocol.TaskControlKind_RecordDelete,
	protocol.TaskControlKind_TranscriptList,
	protocol.TaskControlKind_TranscriptGet,
	protocol.TaskControlKind_TranscriptMessages,
	protocol.TaskControlKind_ScheduleDelete,
	protocol.TaskControlKind_CredentialIssue,
	protocol.TaskControlKind_CredentialRekey,
	protocol.TaskControlKind_WorkspacePush,
	protocol.TaskControlKind_WorkspacePull,
	protocol.TaskControlKind_WorkspaceList,
	protocol.TaskControlKind_WorkspaceRm,
	protocol.TaskControlKind_WorkspaceRename,
}

func TestMapKindsNeedTheirCentralBit(t *testing.T) {
	for _, k := range pureMapKinds {
		bit, ok := CentralCap(k)
		if !ok {
			t.Errorf("%v: not in the central map", k)
			continue
		}
		want := Need{Class: NeedBits, Clauses: []Clause{{ID: ClauseCentral, AnyOf: bit, Report: bit}}}
		if got := RequestNeed(reqOf(k)); !reflect.DeepEqual(got, want) {
			t.Errorf("%v: RequestNeed = %+v, want %+v", k, got, want)
		}
	}
}

// A central kind that also has a request or lookup part still starts with the
// central clause: the central gate checks it first.
func TestCentralClauseComesFirst(t *testing.T) {
	for k := protocol.TaskControlKind(0); k <= lastKind; k++ {
		bit, ok := CentralCap(k)
		if !ok {
			continue
		}
		n := RequestNeed(reqOf(k))
		if n.Class != NeedBits || len(n.Clauses) == 0 || n.Clauses[0] != (Clause{ID: ClauseCentral, AnyOf: bit, Report: bit}) {
			t.Errorf("%v: first clause %+v, want the central %v", k, n.Clauses, bit)
		}
	}
}

func TestNoBitKinds(t *testing.T) {
	cases := map[NeedClass][]protocol.TaskControlKind{
		NeedNone: {
			protocol.TaskControlKind_List,
			protocol.TaskControlKind_ListConns,
			protocol.TaskControlKind_Whoami,
			protocol.TaskControlKind_ListPortForwards,
			protocol.TaskControlKind_ExecRunList,
			protocol.TaskControlKind_TrsfState,
			protocol.TaskControlKind_AgentUnsubscribe,
			protocol.TaskControlKind_AgentListSubscriptions,
			protocol.TaskControlKind_AgentInbox,
			protocol.TaskControlKind_AgentInboxAdvance,
			protocol.TaskControlKind_AgentListRetained,
			protocol.TaskControlKind_AgentReadSeq,
			protocol.TaskControlKind_AgentRetract,
			protocol.TaskControlKind_AwaitList,
			protocol.TaskControlKind_AwaitKill,
			protocol.TaskControlKind_AgentListContacts,
			protocol.TaskControlKind_ProgressSet,
			protocol.TaskControlKind_LifecycleSet,
			protocol.TaskControlKind_AgentReadPage,
			protocol.TaskControlKind_AgentArchives,
			protocol.TaskControlKind_AgentArchiveRead,
			protocol.TaskControlKind_ScheduleList,
			protocol.TaskControlKind_ScheduleShow,
		},
		NeedRetired: {protocol.TaskControlKind_RetiredSubmit, protocol.TaskControlKind_RetiredGetTaskLog, protocol.TaskControlKind_RetiredClientHello,
			protocol.TaskControlKind_RetiredOpenInteractive, protocol.TaskControlKind_RetiredSetCaps, protocol.TaskControlKind_RetiredScheduleCreate, protocol.TaskControlKind_RetiredScheduleEdit,
			protocol.TaskControlKind_RetiredCredentialIssue, protocol.TaskControlKind_RetiredCredentialRekey, protocol.TaskControlKind_RetiredIssueDecide},
		NeedNotRequest: {protocol.TaskControlKind_PermissionDenied},
		NeedIdentity:   {protocol.TaskControlKind_SetCaps, protocol.TaskControlKind_TaskRename},
	}
	for class, kinds := range cases {
		for _, k := range kinds {
			if _, central := CentralCap(k); central {
				t.Errorf("%v: in the central map, but classified %v", k, class)
			}
			n := RequestNeed(reqOf(k))
			if n.Class != class || len(n.Clauses) != 0 || len(n.Later) != 0 {
				t.Errorf("%v: RequestNeed = %+v, want class %v and nothing else", k, n, class)
			}
		}
	}
}

// The issue tracker's needs (design D6, D7): the filer's verbs are one bit,
// deciding is its own bit plus spawn (plus resume instead, for --task), and
// reading takes either bit.
func TestIssueNeeds(t *testing.T) {
	edit := []Clause{{ID: ClauseCentral, AnyOf: protocol.Capability_IssueEdit, Report: protocol.Capability_IssueEdit}}
	for _, k := range []protocol.TaskControlKind{
		protocol.TaskControlKind_IssueNew, protocol.TaskControlKind_IssueEdit, protocol.TaskControlKind_IssuePropose,
		protocol.TaskControlKind_IssueClose, protocol.TaskControlKind_IssueReopen, protocol.TaskControlKind_IssueRm,
		protocol.TaskControlKind_IssueArchive, protocol.TaskControlKind_IssueUnarchive,
	} {
		if got := RequestNeed(reqOf(k)); got.Class != NeedBits || !reflect.DeepEqual(got.Clauses, edit) || len(got.Later) != 0 {
			t.Errorf("%v: %+v, want exactly issue_edit", k, got)
		}
	}
	decide := RequestNeed(reqOf(protocol.TaskControlKind_IssueDecide))
	want := []Clause{
		{ID: ClauseCentral, AnyOf: protocol.Capability_IssueDecide, Report: protocol.Capability_IssueDecide},
		{ID: ClauseIssueSpawn, AnyOf: protocol.Capability_Spawn, Report: protocol.Capability_Spawn},
	}
	if decide.Class != NeedBits || !reflect.DeepEqual(decide.Clauses, want) || len(decide.Later) != 0 {
		t.Errorf("decide: %+v, want issue_decide then spawn, nothing deferred", decide)
	}
	// A drop starts no task, so it is issue_decide alone: no spawn clause.
	var dropBody protocol.IssueDecideRequest
	dropBody.SetDrop(true)
	dropReq := reqOf(protocol.TaskControlKind_IssueDecide)
	dropReq.SetIssueDecide(dropBody)
	if got := RequestNeed(dropReq); got.Class != NeedBits || !reflect.DeepEqual(got.Clauses, want[:1]) || len(got.Later) != 0 {
		t.Errorf("drop: %+v, want exactly issue_decide (no spawn: nothing is started)", got)
	}
	// Variants covers both branches, so the tool list reads a holder of
	// issue_decide alone as able to drop, though not to start a task.
	if !MaySatisfy(protocol.TaskControlKind_IssueDecide, protocol.Capability_IssueDecide) {
		t.Error("issue_decide alone cannot satisfy any decide request: a drop needs only that bit")
	}
	if MaySatisfy(protocol.TaskControlKind_IssueDecide, protocol.Capability_Spawn) {
		t.Error("spawn alone satisfied a decide request: every decide needs issue_decide")
	}
	// A decision naming an ended task resumes it: resume, not spawn (Amendment 4).
	var resumeBody protocol.IssueDecideRequest
	resumeBody.SetTaskPresent(true)
	resumeBody.SetTaskId(protocol.TaskID{Id: [16]byte{7}})
	resumeReq := reqOf(protocol.TaskControlKind_IssueDecide)
	resumeReq.SetIssueDecide(resumeBody)
	wantResume := []Clause{want[0], {ID: ClauseIssueResume, AnyOf: protocol.Capability_Resume, Report: protocol.Capability_Resume}}
	if got := RequestNeed(resumeReq); got.Class != NeedBits || !reflect.DeepEqual(got.Clauses, wantResume) || len(got.Later) != 0 {
		t.Errorf("decide --task: %+v, want issue_decide then resume, nothing deferred", got)
	}
	if !MaySatisfy(protocol.TaskControlKind_IssueDecide, protocol.Capability_IssueDecide|protocol.Capability_Resume) {
		t.Error("issue_decide and resume cannot satisfy any decide request: a decide --task needs only those")
	}
	if got := Possible(protocol.TaskControlKind_IssueDecide); got != protocol.Capability_IssueDecide|protocol.Capability_Spawn|protocol.Capability_Resume|protocol.Capability_RecordPersist {
		t.Errorf("Possible(decide) = %v, want issue_decide|spawn|resume|record_persist", got)
	}
	// A decision saying --record needs record_persist, as an open saying it
	// does (Amendment 14); --no-record needs nothing.
	for _, on := range []bool{false, true} {
		var recBody protocol.IssueDecideRequest
		recBody.Run.PutRecord(on)
		recReq := reqOf(protocol.TaskControlKind_IssueDecide)
		recReq.SetIssueDecide(recBody)
		wantRec := want
		if on {
			wantRec = append(append([]Clause(nil), want...), Clause{ID: ClauseRecordOn, AnyOf: protocol.Capability_RecordPersist, Report: protocol.Capability_RecordPersist})
		}
		if got := RequestNeed(recReq); !reflect.DeepEqual(got.Clauses, wantRec) {
			t.Errorf("decide record=%v: %+v, want %+v", on, got.Clauses, wantRec)
		}
	}
	landed := []Clause{{ID: ClauseIssueLanded, AnyOf: protocol.Capability_IssueEdit, Report: protocol.Capability_IssueEdit}}
	if got := RequestNeed(reqOf(protocol.TaskControlKind_IssueLanded)); got.Class != NeedBits || !reflect.DeepEqual(got.Clauses, landed) || len(got.Later) != 0 {
		t.Errorf("landed: %+v, want exactly issue_edit", got)
	}
	read := []Clause{{ID: ClauseIssueRead, AnyOf: protocol.Capability_IssueView | protocol.Capability_IssueEdit | protocol.Capability_IssueDecide, Report: protocol.Capability_IssueView}}
	for _, k := range []protocol.TaskControlKind{protocol.TaskControlKind_IssueList, protocol.TaskControlKind_IssueShow, protocol.TaskControlKind_IssueStats} {
		if got := RequestNeed(reqOf(k)); got.Class != NeedBits || !reflect.DeepEqual(got.Clauses, read) {
			t.Errorf("%v: %+v, want issue_view, issue_edit or issue_decide, reporting issue_view", k, got)
		}
	}
}

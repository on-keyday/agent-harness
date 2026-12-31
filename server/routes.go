package server

import (
	"sync"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// call is one request the gate admitted.
type call = gate.Call[ConnHandle]

// routes is every request kind's route: what the request is about, which
// decides what the gate checks before the handler runs (server/gate/route.go),
// the kind's own answer for a target out of reach, and the clauses the
// handler checks itself because it checks them after a lookup or another
// answer. A kind with no route is dropped as unhandled.
func (h *TaskHandler) routes() map[protocol.TaskControlKind]gate.Route[ConnHandle] {
	return map[protocol.TaskControlKind]gate.Route[ConnHandle]{
		protocol.TaskControlKind_List:      {Target: gate.Listing(), Handle: h.serveList},
		protocol.TaskControlKind_ListConns: {Target: gate.Listing(), Handle: h.serveListConns},
		protocol.TaskControlKind_Cancel: {
			Target: gate.TaskTarget(taskOfCancel),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_Cancel}
				resp.SetCancel(protocol.CancelStatus{Status: protocol.CancelResult_NoSuchTask})
				return resp
			},
			Handle: h.serveCancel,
		},
		protocol.TaskControlKind_PruneTasks: {Target: gate.Listing(), Handle: h.servePruneTasks},
		protocol.TaskControlKind_OpenInteractive: {Target: gate.Lookup(),
			Deferred: []authority.ClauseID{authority.ClauseControlSeat, authority.ClauseRecordOn},
			Handle:   h.serveOpenInteractive},
		protocol.TaskControlKind_OpenFileTransfer: {
			Target: gate.TaskTarget(taskOfOpenFileTransfer),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_OpenFileTransfer}
				resp.SetOpenFileTransfer(protocol.OpenFileTransferResponse{Status: protocol.OpenFileTransferStatus_NoSuchTask})
				return resp
			},
			Handle: h.serveOpenFileTransfer,
		},
		protocol.TaskControlKind_ListFiles: {
			Target: gate.TaskTarget(taskOfListFiles),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ListFiles}
				resp.SetListFiles(protocol.ListFilesResponse{Status: protocol.ListFilesStatus_NoSuchTask})
				return resp
			},
			Handle: h.serveListFiles,
		},
		protocol.TaskControlKind_GitQuery: {
			Target: gate.TaskTarget(taskOfGitQuery),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_GitQuery}
				resp.SetGitQuery(protocol.GitQueryResponse{Status: protocol.GitQueryStatus_NoSuchTask})
				return resp
			},
			Handle: h.serveGitQuery,
		},
		protocol.TaskControlKind_OpenExecRun: {
			Target: gate.ConditionedTarget(taskOfOpenExecRun),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_OpenExecRun}
				resp.SetOpenExecRun(protocol.ExecRunResponse{Status: protocol.ExecRunStatus_NotFound})
				return resp
			},
			Handle: h.serveOpenExecRun,
		},
		protocol.TaskControlKind_ExecRunList: {Target: gate.Listing(), Handle: h.serveExecRunList},
		protocol.TaskControlKind_ExecRunKill: {Target: gate.Lookup(),
			// exec_run missing answers not_found: a refusal must not confirm
			// that an exec the caller may not see exists.
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ExecRunKill}
				resp.SetExecRunKill(protocol.ExecRunKillResponse{Status: protocol.ExecRunStatus_NotFound})
				return resp
			},
			Handle: h.serveExecRunKill},
		protocol.TaskControlKind_AwaitList: {Target: gate.Listing(), Handle: h.serveAwaitList},
		protocol.TaskControlKind_AwaitKill: {Target: gate.Lookup(),
			Handle: h.serveAwaitKill},
		protocol.TaskControlKind_OpenPortForward: {
			Target: gate.ConditionedTarget(taskOfOpenPortForward),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_OpenPortForward}
				resp.SetOpenPortForward(protocol.OpenPortForwardResponse{Status: protocol.OpenPortForwardStatus_NoSuchTask})
				return resp
			},
			Handle: h.serveOpenPortForward,
		},
		protocol.TaskControlKind_RegisterPortForward: {
			Target: gate.ConditionedTarget(taskOfRegisterPortForward),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RegisterPortForward}
				resp.SetRegisterPortForward(protocol.RegisterPortForwardResponse{Status: protocol.OpenPortForwardStatus_NoSuchTask})
				return resp
			},
			Handle: h.serveRegisterPortForward,
		},
		protocol.TaskControlKind_ListPortForwards: {Target: gate.Listing(), Handle: h.serveListPortForwards},
		protocol.TaskControlKind_KillPortForward: {Target: gate.Lookup(),
			Handle: h.serveKillPortForward},
		protocol.TaskControlKind_OpenForwardTap: {Target: gate.Lookup(),
			Handle: h.serveOpenForwardTap},
		protocol.TaskControlKind_OpenExecTap: {Target: gate.Lookup(),
			Handle: h.serveOpenExecTap},
		protocol.TaskControlKind_AttachSession: {
			Target: gate.TaskTarget(taskOfAttachSession),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_AttachSession}
				resp.SetAttach(protocol.AttachSessionResponse{Status: protocol.AttachSessionStatus_NotFound})
				return resp
			},
			Handle: h.serveAttachSession,
		},
		protocol.TaskControlKind_Notify:       {Target: gate.Own(), Handle: h.serveNotify},
		protocol.TaskControlKind_BoardTopics:  {Target: gate.Topic(), Handle: h.serveBoardTopics},
		protocol.TaskControlKind_BoardPurge:   {Target: gate.Topic(), Handle: h.serveBoardPurge},
		protocol.TaskControlKind_BoardRetract: {Target: gate.Topic(), Handle: h.serveBoardRetract},
		protocol.TaskControlKind_BoardContactsClear: {Target: gate.Lookup(),
			Handle: h.serveBoardContactsClear},
		protocol.TaskControlKind_BoardSubscribers:  {Target: gate.Topic(), Handle: h.serveBoardSubscribers},
		protocol.TaskControlKind_BoardSend:         {Target: gate.Topic(), Handle: h.serveBoardSend},
		protocol.TaskControlKind_BoardWake:         {Target: gate.Topic(), Handle: h.serveBoardWake},
		protocol.TaskControlKind_BoardRetain:       {Target: gate.Topic(), Handle: h.serveBoardRetain},
		protocol.TaskControlKind_BoardFlush:        {Target: gate.Topic(), Handle: h.serveBoardFlush},
		protocol.TaskControlKind_BoardArchive:      {Target: gate.Topic(), Handle: h.serveBoardArchive},
		protocol.TaskControlKind_BoardArchives:     {Target: gate.Topic(), Handle: h.serveBoardArchives},
		protocol.TaskControlKind_BoardArchiveRead:  {Target: gate.Topic(), Handle: h.serveBoardArchiveRead},
		protocol.TaskControlKind_BoardArchivePurge: {Target: gate.Topic(), Handle: h.serveBoardArchivePurge},
		protocol.TaskControlKind_BoardMembership: {Target: gate.Lookup(),
			Handle: h.serveBoardMembership},
		protocol.TaskControlKind_BoardRead:    {Target: gate.Topic(), Handle: h.serveBoardRead},
		protocol.TaskControlKind_Whoami:       {Target: gate.Own(), Handle: h.handleWhoami},
		protocol.TaskControlKind_ProgressSet:  {Target: gate.Own(), Handle: h.serveProgressSet},
		protocol.TaskControlKind_LifecycleSet: {Target: gate.Own(), Handle: h.serveLifecycleSet},
		protocol.TaskControlKind_ProgressClear: {
			Target: gate.TaskTarget(taskOfProgressClear),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ProgressClear}
				resp.SetProgressClear(protocol.ProgressSetResponse{Status: protocol.ProgressSetStatus_NotFound})
				return resp
			},
			Handle: h.serveProgressClear,
		},
		protocol.TaskControlKind_TrsfState:              {Target: gate.Listing(), Handle: h.serveTrsfState},
		protocol.TaskControlKind_AgentSend:              {Target: gate.Topic(), Handle: h.serveAgentSend},
		protocol.TaskControlKind_AgentSubscribe:         {Target: gate.Topic(), Handle: h.serveAgentSubscribe},
		protocol.TaskControlKind_AgentUnsubscribe:       {Target: gate.Topic(), Handle: h.serveAgentUnsubscribe},
		protocol.TaskControlKind_AgentListContacts:      {Target: gate.Topic(), Handle: h.serveAgentListContacts},
		protocol.TaskControlKind_AgentListSubscriptions: {Target: gate.Topic(), Handle: h.serveAgentListSubscriptions},
		protocol.TaskControlKind_AgentWait:              {Target: gate.Topic(), Handle: h.serveAgentWait},
		protocol.TaskControlKind_AgentInbox:             {Target: gate.Topic(), Handle: h.serveAgentInbox},
		protocol.TaskControlKind_AgentInboxAdvance:      {Target: gate.Topic(), Handle: h.serveAgentInboxAdvance},
		protocol.TaskControlKind_AgentListRetained:      {Target: gate.Topic(), Handle: h.serveAgentListRetained},
		protocol.TaskControlKind_AgentReadSeq:           {Target: gate.Topic(), Handle: h.serveAgentReadSeq},
		protocol.TaskControlKind_AgentArchives:          {Target: gate.Topic(), Handle: h.serveAgentArchives},
		protocol.TaskControlKind_AgentArchiveRead:       {Target: gate.Topic(), Handle: h.serveAgentArchiveRead},
		protocol.TaskControlKind_AgentReadPage:          {Target: gate.Topic(), Handle: h.serveAgentReadPage},
		protocol.TaskControlKind_AgentRetract:           {Target: gate.Topic(), Handle: h.serveAgentRetract},
		protocol.TaskControlKind_RestoreTasks: {Target: gate.Lookup(),
			Handle: h.serveRestoreTasks},
		protocol.TaskControlKind_TaskRename: {Target: gate.Lookup(),
			Handle: h.serveTaskRename},
		protocol.TaskControlKind_SetCaps: {Target: gate.Lookup(),
			Handle: h.serveSetCaps},
		protocol.TaskControlKind_SetParent: {Target: gate.Lookup(),
			Handle: h.serveSetParent},
		protocol.TaskControlKind_AwaitIdle: {
			Target: gate.VisibleTarget(taskOfAwaitIdle),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_AwaitIdle}
				resp.SetAwaitIdle(protocol.AwaitIdleResponse{Status: protocol.AwaitIdleStatus_NotFound})
				return resp
			},
			Handle: h.serveAwaitIdle,
		},
		protocol.TaskControlKind_AwaitProgress: {
			Target: gate.VisibleExistingTarget(taskOfAwaitProgress),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_AwaitProgress}
				resp.SetAwaitProgress(protocol.AwaitProgressResponse{Status: protocol.AwaitProgressStatus_NotFound})
				return resp
			},
			Handle: h.serveAwaitProgress,
		},
		protocol.TaskControlKind_RunnerEnroll:    {Target: gate.Infra(), Handle: h.serveRunnerEnroll},
		protocol.TaskControlKind_RunnerUnenroll:  {Target: gate.Infra(), Handle: h.serveRunnerUnenroll},
		protocol.TaskControlKind_RunnerKeys:      {Target: gate.Listing(), Handle: h.serveRunnerKeys},
		protocol.TaskControlKind_ActionPut:       {Target: gate.Infra(), Handle: h.serveActionPut},
		protocol.TaskControlKind_ActionRemove:    {Target: gate.Infra(), Handle: h.serveActionRemove},
		protocol.TaskControlKind_ActionList:      {Target: gate.Listing(), Handle: h.serveActionList},
		protocol.TaskControlKind_RunnerDialAdd:   {Target: gate.Infra(), Handle: h.serveRunnerDialAdd},
		protocol.TaskControlKind_RunnerDialList:  {Target: gate.Infra(), Handle: h.serveRunnerDialList},
		protocol.TaskControlKind_RunnerKick:      {Target: gate.Infra(), Handle: h.serveRunnerKick},
		protocol.TaskControlKind_RunnerServes:    {Target: gate.Infra(), Handle: h.serveRunnerServes},
		protocol.TaskControlKind_OidcShow:        {Target: gate.Infra(), Handle: h.serveOIDC},
		protocol.TaskControlKind_OidcSet:         {Target: gate.Infra(), Handle: h.serveOIDC},
		protocol.TaskControlKind_OidcProviderSet: {Target: gate.Infra(), Handle: h.serveOIDC},
		protocol.TaskControlKind_OidcProviderRm:  {Target: gate.Infra(), Handle: h.serveOIDC},
		protocol.TaskControlKind_UserLogins:      {Target: gate.Listing(), Handle: h.serveUserLogins},
		protocol.TaskControlKind_UserLoginEnd:    {Target: gate.Lookup(), Handle: h.serveUserLogins},
		protocol.TaskControlKind_UserInvite:      {Target: gate.Infra(), Handle: h.serveUserLogins},
		protocol.TaskControlKind_UserUnlink:      {Target: gate.Infra(), Handle: h.serveUserLogins},
		protocol.TaskControlKind_UserEnable:      {Target: gate.Infra(), Handle: h.serveUserLogins},
		protocol.TaskControlKind_UserExpiry:      {Target: gate.Infra(), Handle: h.serveUserLogins},
		protocol.TaskControlKind_RunnerDrain:     {Target: gate.Infra(), Handle: h.serveRunnerDrain},
		protocol.TaskControlKind_RunnerUpdate:    {Target: gate.Infra(), Handle: h.serveRunnerUpdate},
		protocol.TaskControlKind_RunnerMaint:     {Target: gate.Infra(), Handle: h.serveRunnerMaint},
		protocol.TaskControlKind_RunnerRootsEdit: {Target: gate.Infra(), Handle: h.serveRunnerRootsEdit},
		// A direct attempt: the reach is asked over the task, or the runner's
		// tasks (runnerForPrepare).
		protocol.TaskControlKind_PrepareDirect:    {Target: gate.Lookup(), Handle: h.servePrepareDirect},
		protocol.TaskControlKind_RunnerReach:      {Target: gate.Lookup(), Handle: h.serveRunnerReach},
		protocol.TaskControlKind_DirectOutcome:    {Target: gate.Own(), Handle: h.serveDirectOutcome},
		protocol.TaskControlKind_ServerMaint:      {Target: gate.Infra(), Handle: h.serveServerMaint},
		protocol.TaskControlKind_RunnerDialRemove: {Target: gate.Infra(), Handle: h.serveRunnerDialRemove},
		protocol.TaskControlKind_SessionMode: {
			Target: gate.TaskTarget(taskOfSessionMode),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_SessionMode}
				resp.SetSessionMode(protocol.SessionModeResponse{Status: protocol.SessionModeStatus_NotFound})
				return resp
			},
			Handle: h.serveSessionMode,
		},
		protocol.TaskControlKind_ScheduleCreate: {Target: gate.Lookup(),
			Deferred: []authority.ClauseID{authority.ClauseScheduleSpawn, authority.ClauseScheduleResume, authority.ClauseRecordOn},
			Handle:   h.serveSchedule},
		protocol.TaskControlKind_ScheduleEdit: {Target: gate.Lookup(),
			Deferred: []authority.ClauseID{authority.ClauseRecordOn},
			Handle:   h.serveSchedule},
		protocol.TaskControlKind_ScheduleDelete: {Target: gate.Lookup(),
			Handle: h.serveSchedule},
		protocol.TaskControlKind_ScheduleRun: {Target: gate.Lookup(),
			Handle: h.serveSchedule},
		protocol.TaskControlKind_ScheduleList:   {Target: gate.Listing(), Handle: h.serveSchedule},
		protocol.TaskControlKind_ScheduleShow:   {Target: gate.Listing(), Handle: h.serveSchedule},
		protocol.TaskControlKind_IssueNew:       {Target: gate.Lookup(), Handle: h.serveIssue},
		protocol.TaskControlKind_IssueEdit:      {Target: gate.Lookup(), Handle: h.serveIssue},
		protocol.TaskControlKind_IssuePropose:   {Target: gate.Lookup(), Handle: h.serveIssue},
		protocol.TaskControlKind_IssueDecide:    {Target: gate.Lookup(), Handle: h.serveIssue},
		protocol.TaskControlKind_IssueClose:     {Target: gate.Lookup(), Handle: h.serveIssue},
		protocol.TaskControlKind_IssueReopen:    {Target: gate.Lookup(), Handle: h.serveIssue},
		protocol.TaskControlKind_IssueRm:        {Target: gate.Lookup(), Handle: h.serveIssue},
		protocol.TaskControlKind_IssueArchive:   {Target: gate.Lookup(), Handle: h.serveIssue},
		protocol.TaskControlKind_IssueUnarchive: {Target: gate.Lookup(), Handle: h.serveIssue},
		protocol.TaskControlKind_IssueList:      {Target: gate.Listing(), Handle: h.serveIssue},
		// Show defers its bit: the issue a decision started the caller for
		// needs none (gate.Principal.OwnIssue, checked in handleIssue).
		protocol.TaskControlKind_IssueShow: {Target: gate.Listing(),
			Deferred: []authority.ClauseID{authority.ClauseIssueRead},
			Handle:   h.serveIssue},
		protocol.TaskControlKind_IssueStats: {Target: gate.Listing(), Handle: h.serveIssue},
		// Landed defers its bit as Show does: the task whose work landed
		// reports on its own issue with none.
		protocol.TaskControlKind_IssueLanded: {Target: gate.Lookup(),
			Deferred: []authority.ClauseID{authority.ClauseIssueLanded},
			Handle:   h.serveIssue},
		// Workspace copies: no task is their target; the bit is the whole gate
		// (workspace-server-copy spec W3).
		protocol.TaskControlKind_WorkspacePush:   {Target: gate.Infra(), Handle: h.handleWorkspace},
		protocol.TaskControlKind_WorkspacePull:   {Target: gate.Infra(), Handle: h.handleWorkspace},
		protocol.TaskControlKind_WorkspaceList:   {Target: gate.Infra(), Handle: h.handleWorkspace},
		protocol.TaskControlKind_WorkspaceRm:     {Target: gate.Infra(), Handle: h.handleWorkspace},
		protocol.TaskControlKind_WorkspaceRename: {Target: gate.Infra(), Handle: h.handleWorkspace},
		// Caps requests: a task's own entries, a listing filtered by D8, and a
		// decision whose reach is the caps set's (RequireRegrant, in the handler).
		protocol.TaskControlKind_CapsRequest:       {Target: gate.Own(), Handle: h.serveCapsRequest},
		protocol.TaskControlKind_CapsRequestList:   {Target: gate.Listing(), Handle: h.serveCapsRequest},
		protocol.TaskControlKind_CapsRequestDecide: {Target: gate.Lookup(), Handle: h.serveCapsRequest},
		protocol.TaskControlKind_CredentialIssue:   {Target: gate.Infra(), Handle: h.serveCredentialIssue},
		protocol.TaskControlKind_CredentialRekey: {Target: gate.Lookup(),
			Handle: h.serveCredentialRekey},
		protocol.TaskControlKind_RecordList: {Target: gate.Listing(), Handle: h.serveRecord},
		protocol.TaskControlKind_RecordGet: {
			Target: gate.TaskTarget(taskOfRecordGet),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RecordGet}
				resp.SetRecordGet(protocol.RecordGetResponse{Status: protocol.RecordStatus_NotFound})
				return resp
			},
			Handle: h.serveRecord,
		},
		protocol.TaskControlKind_RecordDelete: {
			Target: gate.TaskTarget(taskOfRecordDelete),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RecordDelete}
				resp.SetRecordDelete(protocol.RecordDeleteResponse{Status: protocol.RecordStatus_NotFound})
				return resp
			},
			Handle: h.serveRecord,
		},
		protocol.TaskControlKind_RecordKeep: {Target: gate.Lookup(),
			Deferred: []authority.ClauseID{authority.ClauseRecordKeep},
			Handle:   h.serveRecord},
		protocol.TaskControlKind_RecordSwitch: {Target: gate.Lookup(),
			Deferred: []authority.ClauseID{authority.ClauseRecordSwitch},
			Handle:   h.serveRecord},
		protocol.TaskControlKind_TranscriptList: {
			Target: gate.ConditionedTarget(taskOfTranscriptList),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_TranscriptList}
				resp.SetTranscriptList(protocol.TranscriptResponse{Status: protocol.TranscriptStatus_NoSuchTask})
				return resp
			},
			Handle: h.serveTranscript,
		},
		protocol.TaskControlKind_TranscriptGet: {
			Target: gate.ConditionedTarget(taskOfTranscriptGet),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_TranscriptGet}
				resp.SetTranscriptGet(protocol.TranscriptResponse{Status: protocol.TranscriptStatus_NoSuchTask})
				return resp
			},
			Handle: h.serveTranscript,
		},
		protocol.TaskControlKind_TranscriptMessages: {
			Target: gate.ConditionedTarget(taskOfTranscriptMessages),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_TranscriptMessages}
				resp.SetTranscriptMessages(protocol.TranscriptResponse{Status: protocol.TranscriptStatus_NoSuchTask})
				return resp
			},
			Handle: h.serveTranscript,
		},
		protocol.TaskControlKind_TranscriptTiming: {
			Target: gate.ConditionedTarget(taskOfTranscriptTiming),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_TranscriptTiming}
				resp.SetTranscriptTiming(protocol.TranscriptResponse{Status: protocol.TranscriptStatus_NoSuchTask})
				return resp
			},
			Handle: h.serveTranscript,
		},
		protocol.TaskControlKind_TranscriptUsage: {
			Target: gate.ConditionedTarget(taskOfTranscriptUsage),
			OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
				resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_TranscriptUsage}
				resp.SetTranscriptUsage(protocol.TranscriptResponse{Status: protocol.TranscriptStatus_NoSuchTask})
				return resp
			},
			Handle: h.serveTranscript,
		},
		protocol.TaskControlKind_HostLog:    {Target: gate.Infra(), Handle: h.serveHostLog},
		protocol.TaskControlKind_DialRunner: {Target: gate.Infra(), Handle: h.serveDialRunner},
	}
}

// routerState is the router, built once per handler on first use.
type routerState struct {
	once   sync.Once
	router *gate.Router[ConnHandle]
}

// discardThen is the router's discard: it cancels a refused request's payload
// streams, then runs done. The streams' frames arrive on the receive loop the
// router runs on, so a request that names one is discarded off it.
func discardThen(conn ConnHandle, req *protocol.TaskControlRequest, done func()) {
	ids := payloadStreamsOf(req)
	switch {
	case len(ids) == 0:
		if done != nil {
			done()
		}
	case done == nil:
		discardPayloadStreams(conn, req)
	default:
		go func() {
			for _, id := range ids {
				discardPayloadStream(conn, id)
			}
			done()
		}()
	}
}

func (h *TaskHandler) gateRouter() *gate.Router[ConnHandle] {
	h.router.once.Do(func() {
		h.router.router = gate.NewRouter(gate.Facts(gateFacts{h}), h.routes(), discardThen)
		h.router.router.OnDenied(func(conn ConnHandle, id gate.Identity, kind protocol.TaskControlKind, bit protocol.Capability) protocol.Capability {
			return h.recordDenial(conn.ConnectionID(), id, kind, bit)
		})
	})
	return h.router.router
}

func taskOfCancel(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.Cancel(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfOpenFileTransfer(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.OpenFileTransfer(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfListFiles(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.ListFiles(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfGitQuery(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.GitQuery(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfOpenExecRun(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.OpenExecRun(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfOpenPortForward(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.OpenPortForward(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfRegisterPortForward(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.RegisterPortForward(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfAttachSession(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.Attach(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfProgressClear(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.ProgressClear(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfAwaitIdle(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.AwaitIdle(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfAwaitProgress(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.AwaitProgress(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfSessionMode(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.SessionMode(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfRecordGet(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.RecordGet(); b != nil {
		return b.Ref.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfRecordDelete(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.RecordDelete(); b != nil {
		return b.Ref.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfTranscriptList(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.TranscriptList(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfTranscriptMessages(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.TranscriptMessages(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfTranscriptTiming(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.TranscriptTiming(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfTranscriptUsage(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.TranscriptUsage(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

func taskOfTranscriptGet(r *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if b := r.TranscriptGet(); b != nil {
		return b.TaskId, true
	}
	return protocol.TaskID{}, false
}

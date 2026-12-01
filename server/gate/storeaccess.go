package gate

// G2 (spec §5.6, §5.8): the server functions allowed to read a guarded store
// raw, as "file.go:Function" of the package server source they sit in. The
// server's guard test (server/store_access_guard_test.go) resolves every
// selector to the member it selects and fails on a raw access from any
// other function, on a listed entry that no longer accesses, and on a
// method of a guarded type that is in neither list below. As in callers.go,
// there is no reason column: changing a list is a change to this directory.
//
// The entries are the internal operations (WAL replay, readoption, hold,
// schedule firing, runner messages, the handshake), the Facts and board reach
// implementations, and the accessors in server/read_access.go, which take a
// gate value (boundGrantBase excepted: its callers are in ReadHelperCallers).
// A request path otherwise reads through those accessors; the request-path
// functions listed here directly are these:
//
//   - Registry.Candidates / displaced from the open picker
//     (handleOpenInteractiveWith), the background checks (checkBackgroundRun,
//     applySpec) and the wait reason (waitReasonFor): the runner pool is read
//     without the runner-visibility rule a listing applies. That is F4/F5 of
//     the spec's §6.2, undecided and kept as recorded.
//   - The session lifecycle (startSession, startRecording, finishRecording,
//     runInputsOf, afterMuxStopped): the session's own task, reached from a
//     request only after the create / resume / assign effects that took the
//     open's permits.
//   - The runner dialer (attempt, adoptOrYield), which a runner_dial request
//     starts and which reads the registry to place the dialed connection.
//   - A known limit: G2 does not follow a call through a func field. The
//     TaskHandler fields ResolveVia, RunnerTrsfStateFn and RestorableFn
//     are wired in server.go:New to the listed Server reads resolveVia,
//     runnerByConn and liveTasks, and a request path (dial-runner --via,
//     trsf state, restore) calls them behind its verb's own bit.
//   - capabilities.go:childIndexOf, the creator tree gateFacts.Children and
//     the board reach read: ids only, no row.
//   - Object lookups that apply the gate's reach to the object in the same
//     function, before using it: scheduleFor, scheduleRun, scheduleDetail,
//     scheduleListBody and scheduleBinding (schedule reach; scheduleBinding's
//     order is pinned by TestP3PinScheduleBindingReachPrecedesTaskFacts);
//     killPortForward (its ForwardDirection permit); the runner verbs on
//     an Infra route (handleRunnerKeys, handleRunnerUnenroll,
//     handleRunnerKick, runnersOnKey: the runner_enroll scope over
//     bindings; runnerDialAdd, forwardRunnerHostLog: their central bit
//     covers every runner).
//   - Board reads (spec §5.7: reach stays agentboard's): the agent verbs
//     decide with Readable / Subscribes / the caller's own board identity
//     before reading; the operator's board verbs are admitted for every
//     topic by board_observe. P4 puts the board effects behind wrappers.
//   - Recorded findings, kept (§6.2): scheduleRow names a bound task's
//     status (F7); actionEditRefusals counts holders over every task and
//     schedule (F8). Action definitions are server configuration, read
//     whole by handleActionList and by id in execGate.

// StoreTypes are the guarded types, as "package.Type" relative to the
// module.
var StoreTypes = []string{
	"server.TaskStore", "server.Registry", "server.RunnerKeyStore", "server.ScheduleStore",
	"server.RecordStore", "server.ActionStore", "server.execRegistry", "server.portForwardRegistry",
	"agentboard.Board",
}

// RawStoreAccess maps each raw read of a guarded type, and each of its
// unexported members reached from outside its own methods, to the functions
// that may use it. A member with no callers may not be used raw at all.
var RawStoreAccess = map[string][]string{
	"ActionStore.Get":                    {"exec_run.go:execGate"},
	"ActionStore.List":                   {"action_handler.go:handleActionList"},
	"ActionStore.actions":                {"actions.go:LoadActionStore"},
	"Board.ArchiveOf":                    {"board_archive_handler.go:handleAgentArchiveRead", "board_archive_handler.go:handleBoardArchivePurge", "board_archive_handler.go:handleBoardArchiveRead"},
	"Board.ArchivePage":                  {"board_archive_handler.go:handleBoardArchiveRead"},
	"Board.ArchivePageLive":              {"board_archive_handler.go:handleAgentArchiveRead"},
	"Board.Archives":                     {"board_archive_handler.go:handleBoardArchives"},
	"Board.Contacts":                     {"agent_taskcontrol.go:handleAgentListContacts"},
	"Board.Inbox":                        {"agent_taskcontrol.go:handleAgentInbox"},
	"Board.IsMember":                     {"agent_taskcontrol.go:handleAgentListSubscriptions"},
	"Board.ListRetained":                 {"agent_taskcontrol.go:handleAgentListRetained", "agent_taskcontrol.go:handleAgentReadPage", "board_handler.go:handleBoardRead"},
	"Board.ListRetracted":                {"board_handler.go:handleBoardRead"},
	"Board.ListSubscribers":              {"board_handler.go:handleBoardSubscribers"},
	"Board.ListSubscriptions":            {"agent_taskcontrol.go:handleAgentListSubscriptions"},
	"Board.ListTopics":                   {"board_handler.go:handleBoardTopics"},
	"Board.LookupSeq":                    {},
	"Board.Page":                         {"board_handler.go:handleBoardRead"},
	"Board.PageLive":                     {"agent_taskcontrol.go:handleAgentReadPage"},
	"Board.Registry":                     {"agent_handler.go:establishAgentIdentity", "boardkey.go:boardTaskTicket", "server.go:handleConnection"},
	"Board.ReplyParent":                  {"agent_handler.go:resolveReplyTarget"},
	"Board.Retained":                     {"agent_handler.go:retireRepliedParent", "agent_taskcontrol.go:handleAgentReadSeq"},
	"Board.RetentionOf":                  {"board_handler.go:handleBoardTopics"},
	"Board.RetractedCount":               {"board_handler.go:handleBoardTopics"},
	"Board.RingFloor":                    {"board_handler.go:handleBoardTopics"},
	"Board.Subscribes":                   {"agent_taskcontrol.go:handleAgentReadPage", "agent_taskcontrol.go:handleAgentReadSeq"},
	"RecordStore.List":                   {"read_access.go:latestRecordedRun", "read_access.go:recordsIn"},
	"RecordStore.Read":                   {"read_access.go:readRecord"},
	"RecordStore.Retention":              {"read_access.go:recordRetention"},
	"RecordStore.RetentionOf":            {"gate_facts.go:RecordRetention"},
	"RecordStore.RunRetention":           {"server.go:serve"},
	"RecordStore.cfg":                    {"recordstore.go:SegmentLimit"},
	"RecordStore.closeSegmentFileLocked": {"recordstore.go:closeSegmentLocked"},
	"RecordStore.enforceCapsLocked":      {"recordstore.go:closeSegmentLocked"},
	"RecordStore.loadRun":                {"recordstore.go:NewRecordStore"},
	"RecordStore.mu":                     {"recordstore.go:Close", "recordstore.go:Detach", "recordstore.go:appendLocked", "recordstore.go:closeSegmentLocked", "recordstore.go:openSegmentLocked"},
	"RecordStore.runs":                   {"recordstore.go:Close", "recordstore.go:Detach", "recordstore.go:closeSegmentLocked", "recordstore.go:openSegmentLocked"},
	"RecordStore.runsOf":                 {"recordstore.go:NewRecordStore"},
	"RecordStore.saveMetaLocked":         {"recordstore.go:Close", "recordstore.go:closeSegmentLocked"},
	"RecordStore.segPath":                {"recordstore.go:openSegmentLocked"},
	"Registry.Candidates":                {"background_open.go:checkBackgroundRun", "background_open.go:waitReasonFor", "schedule_handler.go:applySpec", "scheduler.go:Tick", "task_handler.go:handleOpenInteractiveWith"},
	"Registry.Get":                       {"boardkey.go:identityOfConn", "chained_relay_handler.go:Handle", "gate_facts.go:RunnerConnCurrent", "runner_dialer.go:adoptOrYield", "runner_dialer.go:attempt", "runner_kick_handler.go:handleRunnerKick", "server.go:runnerByConn", "session_start.go:StartQueuedSession"},
	"Registry.GetByConnectionID":         {"server.go:connInfoFor"},
	"Registry.GetByIdentity":             {"agent_wake.go:runnerForTask", "dispatch.go:OnCancel", "dispatch.go:resendCancelUntilFinished", "exec_run.go:stopExecOnRunner", "forward_datagram.go:relayForwardDatagram", "hostlog.go:forwardRunnerHostLog", "port_forward_list.go:teardownPortForward", "read_access.go:ownRunner", "read_access.go:runnerOf", "readopt.go:readoptHeldTasks", "readopt.go:readoptTakes", "readopt.go:rebindHeldSessions", "runner_dialer.go:attempt", "runner_handler.go:Handle", "telemetry.go:fillEndpointDrops"},
	"Registry.GetLiveByIdentity":         {"server.go:resolveVia"},
	"Registry.List":                      {"hold.go:RunHoldSequence", "read_access.go:runnersFor", "runner_dialer.go:adoptOrYield", "runner_keys_handler.go:runnersOnKey", "runner_kick_handler.go:handleRunnerKick", "server.go:RegisteredRunners"},
	"Registry.TaskBound":                 {"read_access.go:runnerBound"},
	"Registry.displaced":                 {"background_open.go:waitReasonFor", "gate_facts.go:RunnerConnCurrent", "scheduler.go:Tick"},
	"Registry.isCurrentRunner":           {"gate_facts.go:RunnerCurrentFor"},
	"Registry.ownsTask":                  {"runner_handler.go:acceptTaskReport"},
	"RunnerKeyStore.List":                {"runner_keys_handler.go:handleRunnerKeys"},
	"RunnerKeyStore.Lookup":              {"psk.go:keyEnrolled", "read_access.go:runnersFor", "runner_dialer.go:attempt", "server.go:runnerKeyBinding"},
	"RunnerKeyStore.Resolve":             {"runner_dial_handler.go:runnerDialAdd"},
	"RunnerKeyStore.ResolveIn":           {"runner_keys_handler.go:handleRunnerUnenroll"},
	"RunnerKeyStore.keys":                {"runnerkeys.go:LoadRunnerKeyStore"},
	"ScheduleStore.BoundIDs":             {"read_access.go:schedulesFor"},
	"ScheduleStore.BoundTo":              {"read_access.go:boundScheduleOf", "read_access.go:scheduleBindingOf", "schedule_handler.go:scheduleBinding", "server.go:eventSchedule"},
	"ScheduleStore.EarliestNext":         {"schedule_fire.go:fireDueSchedules", "schedule_fire.go:runSchedules"},
	"ScheduleStore.Get":                  {"gate_facts.go:Schedule", "schedule_handler.go:scheduleDetail", "schedule_handler.go:scheduleFor", "schedule_handler.go:scheduleRun"},
	"ScheduleStore.List":                 {"action_handler.go:actionEditRefusals", "schedule_fire.go:fireDueSchedules", "schedule_fire.go:startSchedules", "schedule_handler.go:scheduleListBody"},
	"ScheduleStore.m":                    {"schedule_store.go:LoadScheduleStore"},
	"TaskStore.BackgroundDeadlines":      {"deadline_watch.go:runDeadlineWatcher"},
	"TaskStore.CheckSpawnLimits":         {"read_access.go:spawnRoomOf"},
	"TaskStore.CountByStatus":            {"server.go:serve"},
	"TaskStore.CredentialLive":           {"gate_facts.go:LiveRecord", "gate_facts.go:RecordCredentialIdentity", "server.go:credentialRevived", "server.go:handleConnection"},
	"TaskStore.DescendantCounts":         {"read_access.go:descendantsFor"},
	"TaskStore.Get":                      {"agent_handler.go:establishAgentIdentity", "agent_wake.go:runnerForTask", "dispatch.go:OnCancel", "dispatch.go:resendCancelUntilFinished", "gate_facts.go:LiveRecord", "gate_facts.go:RunEnded", "gate_facts.go:TaskExists", "hold.go:RunHoldSequence", "hold.go:captureHeldScreen", "hold.go:sweepHeldScreens", "read_access.go:boundGrantBase", "read_access.go:grantOnto", "read_access.go:ownTask", "read_access.go:parentEntry", "read_access.go:recordsIn", "read_access.go:taskFor", "read_access.go:visibleTask", "readopt.go:readoptHeldTasks", "readopt.go:rebindHeldSessions", "record_wiring.go:finishRecording", "record_wiring.go:startRecording", "run_watch.go:runInputsOf", "schedule_fire.go:fireScheduleChecked", "schedule_fire.go:scheduleTaskEvent", "schedule_fire.go:startSchedules", "schedule_handler.go:scheduleBinding", "schedule_handler.go:scheduleRow", "scheduler.go:Tick", "server.go:SetBoard", "server.go:eventTask", "server.go:serve", "session_start.go:StartQueuedSession", "session_start.go:startSession", "task_handler.go:afterMuxStopped", "taskstore_reach.go:PeerCovers", "taskstore_reach.go:PeerGlobal"},
	"TaskStore.List":                     {"action_handler.go:actionEditRefusals", "capabilities.go:childIndexOf", "hold.go:expireHeldTasks", "read_access.go:visibleTasks", "readopt.go:readoptHeldTasks", "server.go:serve"},
	"TaskStore.Live":                     {"server.go:liveTasks"},
	"TaskStore.PeekRepo":                 {"read_access.go:peekResume"},
	"TaskStore.QueuedTasks":              {"scheduler.go:Tick"},
	"TaskStore.SpawnStatus":              {"read_access.go:ownSpawnStatus"},
	"TaskStore.mu":                       {"taskstore_reach.go:CapsOf", "taskstore_reach.go:CreatorOf", "taskstore_reach.go:HasChild", "taskstore_reach.go:Len"},
	"TaskStore.progressLines":            {"progress_snapshot.go:writeProgressSnapshot"},
	"TaskStore.restoreProgress":          {"progress_snapshot.go:loadProgressSnapshot"},
	"TaskStore.tasks":                    {"taskstore_reach.go:HasChild", "taskstore_reach.go:Len", "taskstore_reach.go:entry"},
	"execRegistry.countForTask":          {"read_access.go:execCountFor"},
	"execRegistry.get":                   {"gate_facts.go:ExecOf", "read_access.go:execRegistered", "read_access.go:visibleExec"},
	"execRegistry.list":                  {"exec_run.go:DropExecRunsForConn", "exec_run.go:visibleExecRuns", "forward_events.go:sweepExecStats"},
	"portForwardRegistry.get":            {"forward_datagram.go:relayForwardDatagram", "gate_facts.go:ForwardOf", "port_forward.go:handleRemoteForwardConn", "port_forward_list.go:handleForwardEnded", "port_forward_list.go:killPortForward", "read_access.go:forwardForOpen", "read_access.go:forwardRegistered", "read_access.go:visibleForward", "telemetry.go:fillEndpointDrops"},
	"portForwardRegistry.list":           {"forward_events.go:runStatsSweeper", "forward_events.go:sweepForwardStats", "port_forward_list.go:DropPortForwardsForConn", "port_forward_list.go:DropRunnerStateForwards", "port_forward_list.go:reapTaskPortForwards", "port_forward_list.go:visiblePortForwards"},
	"portForwardRegistry.snapshot":       {"server.go:DumpTrsfState"},
}

// StoreEffects are the guarded types' other methods: writes that take the
// permits P2 made them take, and the board effects P4 puts behind wrappers.
// G2 does not restrict them; listing them here is what makes a method added
// to a guarded type a decision, not a default.
var StoreEffects = []string{
	"ActionStore.Create", "ActionStore.Edit", "ActionStore.Remove", "Board.Archive",
	"Board.ArchivePurge", "Board.Attach", "Board.AttachStore", "Board.AttachTicketless",
	"Board.ClearContacts", "Board.ClearRetain", "Board.Close", "Board.Detach",
	"Board.Flush", "Board.ForceRetractSeq", "Board.ForgetShown", "Board.GrantableBy",
	"Board.InboxAdvance", "Board.Join", "Board.Leave", "Board.MaxPayload",
	"Board.NoteDelivered", "Board.Publishable", "Board.PublishableBy", "Board.PurgeSeq",
	"Board.PurgeTopic", "Board.Readable", "Board.RegisterTask",
	"Board.Retain", "Board.RetireSeq", "Board.RetractSeq", "Board.Revoke",
	"Board.Send", "Board.SetNameSource", "Board.SetOnDeliver", "Board.SetReach",
	"Board.Subscribe", "Board.SubscribeTask", "Board.Unsubscribe", "Board.UnsubscribeTask",
	"Board.Wait", "Board.Wake", "RecordStore.CompressLeftovers", "RecordStore.Delete",
	"RecordStore.FinishRun", "RecordStore.OpenRun", "RecordStore.SetRetention", "Registry.Add",
	"Registry.BindTask", "Registry.NoteTaskActivity", "Registry.Remove", "Registry.SetLink",
	"Registry.UnbindTask", "RunnerKeyStore.Enroll", "RunnerKeyStore.Remove", "ScheduleStore.Delete",
	"ScheduleStore.Put", "ScheduleStore.Settle", "ScheduleStore.Update", "ScheduleStore.UpdateForTask",
	"TaskStore.Assign", "TaskStore.AssignIfQueued", "TaskStore.BindBackground", "TaskStore.Cancel",
	"TaskStore.CancelBackgroundRun", "TaskStore.Create", "TaskStore.CreateCredential", "TaskStore.CreateWithinLimits",
	"TaskStore.CreateWithinLimitsID", "TaskStore.ExpireCredential", "TaskStore.FailHeld", "TaskStore.Finish",
	"TaskStore.MarkAttached", "TaskStore.MarkFailed", "TaskStore.MarkHold", "TaskStore.MarkReadopted",
	"TaskStore.PruneByIDs", "TaskStore.PruneTerminal", "TaskStore.RekeyCredential", "TaskStore.RekeyCredentialDeferred",
	"TaskStore.ReplayEvents", "TaskStore.RestoreFromWAL", "TaskStore.Resume", "TaskStore.SetCaps",
	"TaskStore.SetDetached", "TaskStore.SetLifecycle", "TaskStore.SetName", "TaskStore.SetParent",
	"TaskStore.SetProgress", "TaskStore.SetRecord", "TaskStore.SetResumeConversation", "TaskStore.SetRingBufferBytes",
	"TaskStore.SetWAL", "TaskStore.SetWorktreeDir", "TaskStore.SwapWithParent", "TaskStore.SwitchRunMode",
	"TaskStore.TouchCredential", "execRegistry.add", "execRegistry.markConnGone", "execRegistry.remove",
	"portForwardRegistry.add", "portForwardRegistry.addPending", "portForwardRegistry.remove", "portForwardRegistry.removePending",
	"portForwardRegistry.signalSetup",
}

// ReadHelperCallers lists, for each function in RawStoreAccess that reads a
// row for an id it is handed rather than through a gate value, the functions
// that may call it (a call or a function value). A request handler that wants
// a row cannot reach one through these without being listed here.
var ReadHelperCallers = map[string][]string{
	// A session's start and end: the open that created or resumed the task
	// (after the effects that took its permits), a queued start, readoption,
	// and the session's own end hooks.
	"session_start.go:startSession":    {"session_start.go:StartQueuedSession", "task_handler.go:handleOpenInteractiveWith"},
	"record_wiring.go:startRecording":  {"readopt.go:rebindHeldSessions", "session_start.go:startSession"},
	"record_wiring.go:finishRecording": {"readopt.go:rebindHeldSessions", "server.go:New", "task_handler.go:afterMuxStopped"},
	"run_watch.go:runInputsOf":         {"run_watch.go:armRunWatcher"},
	"task_handler.go:afterMuxStopped":  {"session_start.go:startSession"},
	// The grant a schedule stores, past its schedule reach / power checks.
	"read_access.go:boundGrantBase": {"schedule_handler.go:storedGrant"},
	// The board reach source's own methods.
	"taskstore_reach.go:entry":      {"taskstore_reach.go:CapsOf", "taskstore_reach.go:CreatorOf"},
	"taskstore_reach.go:CapsOf":     {},
	"taskstore_reach.go:CreatorOf":  {},
	"taskstore_reach.go:HasChild":   {},
	"taskstore_reach.go:PeerCovers": {},
	"taskstore_reach.go:PeerGlobal": {},
	"taskstore_reach.go:Len":        {},
	// The Facts implementation: the gate calls it through the gate.Facts
	// interface, which the call graph does not attribute, so an entry with
	// no callers forbids every direct call from the server.
	"gate_facts.go:LiveRecord":        {},
	"gate_facts.go:Children":          {},
	"gate_facts.go:TaskExists":        {"board_handler.go:handleBoardMembership", "set_caps_handler.go:finishSetCaps", "set_caps_handler.go:handleSetCaps", "set_parent_handler.go:handleSetParent", "task_rename.go:handleTaskRename"},
	"gate_facts.go:ForwardOf":         {},
	"gate_facts.go:ExecOf":            {},
	"gate_facts.go:RecordRetention":   {},
	"gate_facts.go:RunEnded":          {},
	"gate_facts.go:ConnGeneration":    {},
	"gate_facts.go:RunnerConnCurrent": {},
	"gate_facts.go:RunnerCurrentFor":  {},
	"gate_facts.go:RecordDefault":     {},
	"gate_facts.go:Schedule":          {},
	// The wrappers one hop up.
	"schedule_handler.go:storedGrant":     {"action_handler.go:scheduleRewritable", "schedule_handler.go:scheduleCreateChecked", "schedule_handler.go:scheduleEditChecked"},
	"session_start.go:StartQueuedSession": {"server.go:New"},
	"schedule_handler.go:scheduleRow":     {"schedule_handler.go:scheduleDetail", "schedule_handler.go:scheduleListBody"},
	"read_access.go:parentEntry":          {"list_rows.go:listOneRow", "task_handler.go:handleList"},
}

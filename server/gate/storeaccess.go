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
// schedule firing, an issue's start — decideIssue reads only the task its
// IssueStart covers for resume —, an issue's delivery check at its task's end,
// runner messages, the handshake), the Facts and board reach
// implementations, and the accessors in server/read_access.go, which take a
// gate value (a permit, a VisibleSet, a ParentRead, a RunnerReach, the
// caller's Principal or the admitted call). A request path otherwise reads
// through those accessors; the request-path functions listed here directly
// are these:
//
//   - Registry.Candidates / displaced from the open picker
//     (handleOpenInteractiveWith), the background checks (profileOffered,
//     which checkBackgroundRun and an issue decision's start call; applySpec)
//     and the wait reason (waitReasonFor), Registry.PlacementCandidates and
//     DrainedCandidates for the drained runner that is the reason
//     (drainRefusal: names only what the caller's RunnerView shows; and the
//     two checks above), and Registry.Selected
//     from runnersLackingRoot, which the open picker, applySpec and
//     waitReasonFor reach once Candidates found none (lacksRootRefusal adds
//     roots only for a caller that sees every runner): the runner pool is read
//     without the runner-visibility rule a listing applies. That is F4/F5 of
//     the spec's §6.2, undecided and kept as recorded.
//   - The session lifecycle (startSession, startRecording, finishRecording,
//     runInputsOf, afterMuxStopped): the session's own task, reached from a
//     request only after the create / resume / assign effects that took the
//     open's permits.
//   - The runner dialer (attempt, adoptOrYield, relayHops), which a runner_dial
//     request starts and which reads the registry to place the dialed connection
//     (relayHops: the ids of the runners a relayed dial goes through, to lock them).
//   - The relays in front of a runner (chained_relay_handler.go:Handle, a
//     runner's own request, and setupDataPlane, behind the permit of the
//     request that opens the data plane): each relay's current connection, by
//     the identity the runner's entry names, to send it an EstablishRelay.
//     No row reaches the requester; a relay that refuses is named by its
//     connection id in the error, as before.
//   - A known limit: G2 does not follow a call through a func field. The
//     TaskHandler fields ResolveVia, RunnerTrsfStateFn and RestorableFn
//     are wired in server.go:New to the listed Server reads resolveVia,
//     runnerByConn and liveTasks, and a request path (dial-runner --via,
//     trsf state, restore) calls them behind its verb's own bit.
//   - capabilities.go:childIndexOf, the creator tree gateFacts.Children and
//     the board reach read: ids only, no row.
//   - killPortForward (its ForwardDirection permit, checked against the
//     forward it reads) and runnersOnKey (the runners on a key the caller's
//     runner_enroll reach admitted; its callers are in ReadHelperCallers).
//   - Whose task it is (users spec §4): TaskStore.placing, OwnerOf, OwnerLive,
//     IsUser and UserName, and Registry.serves / runnerServes, answer from ids
//     the request already names or the caller's own; none returns a row.
//     Registry.selectedNotServing (notServedRefusal) answers the operator only.
//   - A move between owners (handleSetParent, behind its Reparent permit) reads
//     every schedule to find those of the moved tasks (scheduleMoveProblem,
//     recordScheduleOwner), and returns none.
//   - TaskStore.Live from restoreScope: which links of the WAL are out of date,
//     for the caller's own prune reach.
//   - The board (spec §5.7: reach stays agentboard's): its reach decisions
//     are read only by the gate's Facts (gate_facts.go); its reads and the
//     effects a reach check guards only by the wrappers in
//     server/board_reads.go and server/board_effects.go, which take a gate
//     value. The verbs that act on the caller's own board state (subscribe,
//     wait, inbox, contacts, its subscriptions, retract its own message)
//     are listed with their handler: agentboard decides inside them.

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
	"ActionStore.Get":                    {"read_access.go:actionFor"},
	"ActionStore.List":                   {"read_access.go:actionDefinitions"},
	"ActionStore.actions":                {"actions.go:LoadActionStore"},
	"Board.Archive":                      {"board_effects.go:boardArchive"},
	"Board.ArchiveOf":                    {"board_archive_handler.go:handleBoardArchivePurge", "board_reads.go:boardArchiveOf", "gate_facts.go:BoardArchiveTopic"},
	"Board.ArchivePage":                  {"board_reads.go:boardArchivePage"},
	"Board.ArchivePageLive":              {"board_reads.go:boardArchivePageLive"},
	"Board.Archives":                     {"board_reads.go:boardArchives"},
	"Board.ClearRetain":                  {"board_effects.go:boardClearRetain"},
	"Board.Contacts":                     {"agent_taskcontrol.go:handleAgentListContacts"},
	"Board.Flush":                        {"board_effects.go:boardFlush"},
	"Board.GrantableBy":                  {"gate_facts.go:BoardGrantableBy"},
	"Board.Inbox":                        {"agent_taskcontrol.go:handleAgentInbox"},
	"Board.InboxAdvance":                 {"agent_taskcontrol.go:handleAgentInboxAdvance"},
	"Board.IsMember":                     {"agent_taskcontrol.go:handleAgentListSubscriptions"},
	"Board.Join":                         {"board_effects.go:boardJoin"},
	"Board.Leave":                        {"board_effects.go:boardLeave"},
	"Board.ListRetained":                 {"board_reads.go:boardListRetained", "board_reads.go:boardOwnRetained"},
	"Board.ListRetracted":                {"board_reads.go:boardListRetracted"},
	"Board.ListSubscribers":              {"board_reads.go:boardListSubscribers"},
	"Board.ListSubscriptions":            {"agent_taskcontrol.go:handleAgentListSubscriptions"},
	"Board.ListTopics":                   {"board_reads.go:boardListTopics"},
	"Board.LookupSeq":                    {},
	"Board.NoteDelivered":                {"agent_taskcontrol.go:deliveredBody"},
	"Board.Page":                         {"board_reads.go:boardPage"},
	"Board.PageLive":                     {"board_reads.go:boardPageLive"},
	"Board.Publishable":                  {"gate_facts.go:BoardPublishable"},
	"Board.PublishableBy":                {"gate_facts.go:BoardPublishableBy"},
	"Board.Readable":                     {"gate_facts.go:BoardReadable"},
	"Board.Registry":                     {"agent_handler.go:establishAgentIdentity", "boardkey.go:boardTaskTicket", "server.go:handleConnection"},
	"Board.ReplyParent":                  {"agent_handler.go:resolveReplyTarget"},
	"Board.Retain":                       {"board_effects.go:boardRetain"},
	"Board.Retained":                     {"agent_handler.go:retireRepliedParent", "board_reads.go:boardRetained", "gate_facts.go:BoardSeqTopic"},
	"Board.RetentionOf":                  {"board_reads.go:boardRetentionOf"},
	"Board.RetractSeq":                   {"agent_taskcontrol.go:handleAgentRetract"},
	"Board.RetractedCount":               {"board_reads.go:boardRetractedCount"},
	"Board.RingFloor":                    {"board_reads.go:boardRingFloor"},
	"Board.Send":                         {"board_effects.go:boardSend", "board_effects.go:boardSendAdmitted"},
	"Board.Subscribe":                    {"agent_taskcontrol.go:handleAgentSubscribe"},
	"Board.SubscribeTask":                {"board_effects.go:boardSubscribeTask"},
	"Board.Subscribes":                   {"gate_facts.go:BoardSubscribes"},
	"Board.Unsubscribe":                  {"agent_taskcontrol.go:handleAgentSubscribe"},
	"Board.UnsubscribeTask":              {"board_effects.go:boardUnsubscribeTask"},
	"Board.Wait":                         {"agent_taskcontrol.go:handleAgentWait"},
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
	"Registry.Candidates":                {"background_open.go:profileOffered", "background_open.go:waitReasonFor", "schedule_handler.go:applySpec", "task_handler.go:handleOpenInteractiveWith"},
	"Registry.DrainedCandidates":         {"background_open.go:profileOffered", "background_open.go:waitReasonFor", "runner_drain_handler.go:drainRefusal"},
	"Registry.Get":                       {"boardkey.go:identityOfConn", "chained_relay_handler.go:Handle", "gate_facts.go:RunnerConnCurrent", "read_access.go:runnerConnShown", "read_access.go:runnerConnected", "runner_dialer.go:adoptOrYield", "runner_dialer.go:attempt", "runner_handler.go:dispatch", "server.go:runnerByConn", "session_start.go:StartQueuedSession"},
	"Registry.GetByConnectionID":         {"server.go:connInfoFor"},
	"Registry.GetByIdentity":             {"agent_wake.go:runnerForTask", "task_usage.go:requestUsageSample", "dispatch.go:OnCancel", "dispatch.go:resendCancelUntilFinished", "exec_run.go:stopExecOnRunner", "forward_datagram.go:relayForwardDatagram", "port_forward_list.go:teardownPortForward", "read_access.go:ownRunner", "read_access.go:runnerOnRoute", "readopt.go:readoptHeldTasks", "readopt.go:readoptTakes", "readopt.go:rebindHeldSessions", "runner_dialer.go:attempt", "runner_handler.go:dispatch", "telemetry.go:fillEndpointDrops"},
	"Registry.GetLiveByIdentity":         {"chained_relay_handler.go:Handle", "dataplane.go:setupDataPlane", "runner_dialer.go:relayHops", "server.go:resolveVia"},
	"Registry.HostOf":                    {"read_access.go:runnerForHostLog", "read_access.go:runnerKeyOf"},
	"Registry.PlacementCandidates":       {"runner_drain_handler.go:drainRefusal", "scheduler.go:Tick"},
	"Registry.ReadCandidates":            {"read_access.go:readRunnersOf"},
	"Registry.ReadRunner":                {"read_access.go:runnerForHostLog"},
	"Registry.List":                      {"hold.go:RunHoldSequence", "maintenance_server.go:serverLiveTasks", "read_access.go:maintRunners", "read_access.go:observingRunners", "read_access.go:reachableRunners", "read_access.go:runnersAndOrdersFor", "runner_dialer.go:adoptOrYield", "runner_keys_handler.go:runnersOnKey", "server.go:RegisteredRunners"},
	"Registry.Selected":                  {"background_open.go:runnersLackingRoot"},
	"Registry.TaskBound":                 {"read_access.go:runnerBound", "schedule_fire.go:fireScheduleChecked"},
	"Registry.displaced":                 {"background_open.go:waitReasonFor", "gate_facts.go:RunnerConnCurrent", "scheduler.go:Tick"},
	"Registry.isCurrentRunner":           {"gate_facts.go:RunnerCurrentFor"},
	"Registry.lastRunner":                {"issue_deliver.go:taskDirtyPaths", "read_access.go:readRunnersOf", "read_access.go:runnerOf"},
	"Registry.ownsTask":                  {"gate_facts.go:RunnerOwnsTask"},
	"RunnerKeyStore.List":                {"read_access.go:maintRunners", "read_access.go:reachableRunnerKeys", "read_access.go:runnerNamer", "read_access.go:runnersAndOrdersFor", "runner_update_handler.go:opEnded"},
	"RunnerKeyStore.Lookup":              {"psk.go:keyEnrolled", "read_access.go:dialRecordInReach", "read_access.go:runnersAndOrdersFor", "runner_dialer.go:attempt", "server.go:New", "server.go:runnerKeyBinding"},
	// Resolve reaches every key regardless of scope; no production caller
	// may use it (dial records resolve through ResolveIn, runner_admin by scope R1).
	"RunnerKeyStore.Resolve":        {},
	"RunnerKeyStore.ResolveIn":      {"read_access.go:reachableRunnerKey", "read_access.go:runnerKeyForDial"},
	"RunnerKeyStore.keys":           {"runnerkeys.go:LoadRunnerKeyStore"},
	"ScheduleStore.BoundIDs":        {"read_access.go:schedulesFor"},
	"ScheduleStore.BoundTo":         {"read_access.go:boundScheduleOf", "read_access.go:scheduleBindingOf", "server.go:eventSchedule"},
	"ScheduleStore.EarliestNext":    {"schedule_fire.go:fireDueSchedules", "schedule_fire.go:runSchedules"},
	"ScheduleStore.Get":             {"gate_facts.go:Schedule", "read_access.go:scheduleOf"},
	"ScheduleStore.List":            {"read_access.go:actionHolders", "read_access.go:readableSchedules", "schedule_fire.go:fireDueSchedules", "schedule_fire.go:startSchedules", "users.go:ownsSchedule", "users.go:recordScheduleOwner", "users.go:scheduleMoveProblem"},
	"ScheduleStore.m":               {"schedule_store.go:LoadScheduleStore"},
	"TaskStore.BackgroundDeadlines": {"deadline_watch.go:runDeadlineWatcher"},
	"TaskStore.CheckSpawnLimits":    {"read_access.go:spawnRoomOf"},
	"TaskStore.CountByStatus":       {"server.go:serve"},
	"TaskStore.CredentialAccepts":   {"gate_facts.go:LiveRecord", "gate_facts.go:RecordCredentialIdentity"},
	"TaskStore.CredentialLive":      {"server.go:handleConnection"},
	"TaskStore.CredentialLoginKeys": {"server.go:handleConnection"},
	"TaskStore.CredentialStateOf":   {"server.go:credentialRevived", "taskstore_reach.go:Lapsed"},
	"TaskStore.DescendantCounts":    {"read_access.go:descendantsFor"},
	"TaskStore.Get":                 {"agent_handler.go:establishAgentIdentity", "agent_wake.go:runnerForTask", "dispatch.go:OnCancel", "dispatch.go:resendCancelUntilFinished", "gate_facts.go:LastRunner", "gate_facts.go:LiveRecord", "gate_facts.go:RunEnded", "gate_facts.go:TaskExists", "hold.go:RunHoldSequence", "hold.go:captureHeldScreen", "hold.go:sweepHeldScreens", "issue_deliver.go:taskDirtyPaths", "issue_start.go:decideIssue", "issue_start.go:startIssues", "read_access.go:boundTaskStatus", "read_access.go:grantOnto", "read_access.go:liveTasksInRoot", "read_access.go:ownTask", "read_access.go:parentEntry", "read_access.go:recordsIn", "read_access.go:taskFor", "read_access.go:visibleTask", "readopt.go:readoptHeldTasks", "readopt.go:rebindHeldSessions", "record_wiring.go:finishRecording", "record_wiring.go:startRecording", "run_watch.go:runInputsOf", "schedule_fire.go:fireScheduleChecked", "schedule_fire.go:scheduleTaskEvent", "schedule_fire.go:startSchedules", "scheduler.go:Tick", "server.go:SetBoard", "server.go:eventTask", "server.go:serve", "session_start.go:StartQueuedSession", "session_start.go:startSession", "task_handler.go:afterMuxStopped", "taskstore_reach.go:PeerCovers", "taskstore_reach.go:PeerGlobal", "users.go:scheduleOwner"},
	"TaskStore.IsUser":              {"oidc_logins.go:forgetPrunedUsers", "server.go:New", "task_handler.go:serveCancel", "task_rename.go:handleTaskRename", "users.go:servedFromWire", "workspace_store.go:forgetWorkspacesOf"},
	"TaskStore.List":                {"capabilities.go:childIndexOf", "hold.go:expireHeldTasks", "read_access.go:actionHolders", "read_access.go:runnerForHostLog", "read_access.go:visibleTasks", "readopt.go:readoptHeldTasks", "server.go:serve", "users.go:userEnded"},
	"TaskStore.Live":                {"restore_handler.go:restoreScope", "server.go:liveTasks"},
	"TaskStore.OwnerLive":           {"server.go:serve", "schedule_fire.go:fireScheduleChecked"},
	"TaskStore.OwnerOf":             {"restore_handler.go:handleRestoreTasks", "schedule_handler.go:applySpec", "session_start.go:startSession", "set_parent_handler.go:handleSetParent", "users.go:actorHasOwner"},
	"TaskStore.PeekRepo":            {"read_access.go:peekResume"},
	"TaskStore.QueuedTasks":         {"scheduler.go:Tick"},
	"TaskStore.SpawnStatus":         {"read_access.go:ownSpawnStatus"},
	"TaskStore.UserName":            {"oidc_logins.go:watchLogins", "oidc_logins.go:watchLogins", "read_access.go:notServedRefusal", "whoami.go:handleWhoami"},
	// The two handlers answer the operator, or a user about their own row.
	"TaskStore.Users":               {"oidc_handler.go:oidcConfigBody", "oidc_handler.go:serveOIDC", "oidc_handler.go:serveUserLogins"},
	"TaskStore.mu":                  {"taskstore_reach.go:CapsOf", "taskstore_reach.go:CreatorOf", "taskstore_reach.go:HasChild", "taskstore_reach.go:Len"},
	"TaskStore.placing":             {"background_open.go:openBackground", "issue_start.go:decideIssue", "task_handler.go:handleOpenInteractiveWith"},
	"TaskStore.progressLines":       {"progress_snapshot.go:writeProgressSnapshot"},
	"TaskStore.restoreProgress":     {"progress_snapshot.go:loadProgressSnapshot"},
	"TaskStore.tasks":               {"taskstore_reach.go:HasChild", "taskstore_reach.go:Len", "taskstore_reach.go:entry"},
	"execRegistry.countForTask":     {"read_access.go:execCountFor"},
	"execRegistry.get":              {"gate_facts.go:ExecOf", "read_access.go:execRegistered", "read_access.go:tappableExec"},
	"execRegistry.list":             {"exec_run.go:DropExecRunsForConn", "exec_run.go:DropExecRunsForRunner", "exec_run.go:visibleExecRuns", "forward_events.go:sweepExecStats"},
	"portForwardRegistry.get":       {"forward_datagram.go:relayForwardDatagram", "gate_facts.go:ForwardOf", "port_forward.go:handleForwardSetupResult", "port_forward.go:handleRemoteForwardConn", "port_forward_list.go:handleForwardEnded", "port_forward_list.go:killPortForward", "read_access.go:directForwardOf", "read_access.go:forwardForOpen", "read_access.go:forwardRegistered", "read_access.go:tappableForward", "telemetry.go:fillEndpointDrops"},
	"portForwardRegistry.list":      {"forward_events.go:runStatsSweeper", "forward_events.go:sweepForwardStats", "port_forward_list.go:DropPortForwardsForConn", "port_forward_list.go:DropRunnerStateForwards", "port_forward_list.go:reapTaskPortForwards", "port_forward_list.go:visiblePortForwards"},
	"portForwardRegistry.snapshot":  {"server.go:DumpTrsfState"},
	"Registry.runnerServes":         {"server.go:New"},
	"Registry.selectedNotServing":   {"read_access.go:notServedRefusal"},
	"Registry.serves":               {"gate_facts.go:RunnerServes", "read_access.go:runnersAndOrdersFor", "session_start.go:startSession"},
	"TaskStore.userNameTakenLocked": {"users.go:checkUserLocked"},
}

// StoreEffects are the guarded types' other methods: writes that take the
// permits P2 made them take, the board's lifecycle, and the board effects no
// reach check guards (their kinds are admitted by a central bit alone). The
// board effects a reach check guards are in RawStoreAccess, callable only from
// their wrappers in server/board_effects.go.
// G2 does not restrict them; listing them here is what makes a method added
// to a guarded type a decision, not a default.
var StoreEffects = []string{
	"ActionStore.Create", "ActionStore.Edit", "ActionStore.Remove", "Board.ArchivePurge", "Board.Attach",
	"Board.AttachStore", "Board.AttachTicketless", "Board.ClearContacts", "Board.Close", "Board.Detach",
	"Board.ForceRetractSeq", "Board.ForgetShown", "Board.MaxPayload", "Board.PurgeSeq", "Board.PurgeTopic",
	"Board.RegisterTask", "Board.RetireSeq", "Board.Revoke", "Board.SetNameSource", "Board.SetOnDeliver",
	"Board.SetReach", "Board.Wake", "RecordStore.CompressLeftovers", "RecordStore.Delete",
	"RecordStore.FinishRun", "RecordStore.OpenRun", "RecordStore.SetRetention", "Registry.Add",
	"Registry.BindHeldTask", "Registry.BindTask", "Registry.NoteTaskActivity", "Registry.Remove", "Registry.SetLink",
	"Registry.SetDraining", "Registry.SetHostStats", "Registry.SetHostCPUUsage", "Registry.SetHostMachine", "Registry.SetDirectSocket", "Registry.SetUpdateTargets", "Registry.SetMaintenanceTargets", "Registry.SetRootsFileError", "Registry.UnbindTask", "Registry.UpdateAgents", "Registry.UpdateConfig", "RunnerKeyStore.Enroll", "RunnerKeyStore.Remove", "RunnerKeyStore.SetServes", "ScheduleStore.Delete",
	"ScheduleStore.Put", "ScheduleStore.Settle", "ScheduleStore.Update", "ScheduleStore.UpdateForTask",
	"TaskStore.Assign", "TaskStore.AssignIfQueued", "TaskStore.BindBackground", "TaskStore.Cancel",
	"TaskStore.CancelBackgroundRun", "TaskStore.CancelRunningRun", "TaskStore.Create", "TaskStore.CreateCredential", "TaskStore.CreateUser",
	"TaskStore.CreateWithinLimits", "TaskStore.CreateWithinLimitsID", "TaskStore.ExpireCredential",
	"TaskStore.FailHeld", "TaskStore.Finish", "TaskStore.MarkAttached", "TaskStore.MarkFailed",
	"TaskStore.MarkHold", "TaskStore.MarkReadopted", "TaskStore.PersistReplaySweep", "TaskStore.PruneByIDs", "TaskStore.PruneTerminal",
	"TaskStore.RekeyCredential", "TaskStore.RekeyCredentialDeferred", "TaskStore.ReplayEvents",
	"TaskStore.RestoreFromWAL", "TaskStore.Resume", "TaskStore.SetCaps", "TaskStore.SetDetached",
	"TaskStore.SetLifecycle", "TaskStore.SetName", "TaskStore.SetParent", "TaskStore.SetProgress",
	"TaskStore.SetRecord", "TaskStore.SetResumeConversation", "TaskStore.SetRingBufferBytes",
	"TaskStore.SetExecRunPlace", "TaskStore.SetUsage", "TaskStore.SetUserExpiry", "TaskStore.SetWAL", "TaskStore.SetWorktreeDir", "TaskStore.SwapWithParent", "TaskStore.SwitchRunMode",
	"TaskStore.TouchCredential", "execRegistry.add", "execRegistry.markConnGone", "execRegistry.remove",
	"portForwardRegistry.add", "portForwardRegistry.addPending", "portForwardRegistry.remove",
	"portForwardRegistry.removePending", "portForwardRegistry.signalSetup",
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
	// The board reach source's own methods.
	"taskstore_reach.go:entry":      {"taskstore_reach.go:CapsOf", "taskstore_reach.go:CreatorOf"},
	"taskstore_reach.go:CapsOf":     {},
	"taskstore_reach.go:CreatorOf":  {},
	"taskstore_reach.go:HasChild":   {},
	"taskstore_reach.go:PeerCovers": {},
	"taskstore_reach.go:PeerGlobal": {},
	"taskstore_reach.go:Lapsed":     {},
	"taskstore_reach.go:Len":        {},
	// The Facts implementation: the gate calls it through the gate.Facts
	// interface, which the call graph does not attribute, so an entry with
	// no callers forbids every direct call from the server.
	"gate_facts.go:LiveRecord": {},
	"gate_facts.go:Children":   {},
	// caps_request_handler.go:capsRequestDecide and capsRequestForget answer
	// no_such_task for an id the store does not hold before they ask
	// RequireRegrant, as caps set does;
	// server.go:New hands TaskExists to the caps-request list, which drops
	// the entries of a pruned task (an existence read, no row returned).
	"gate_facts.go:TaskExists": {"board_handler.go:handleBoardMembership", "caps_request_handler.go:capsRequestDecide", "caps_request_handler.go:capsRequestForget", "server.go:New",
		"set_caps_handler.go:applySetCaps", "set_caps_handler.go:finishSetCaps", "set_parent_handler.go:handleSetParent", "task_rename.go:handleTaskRename"},
	"gate_facts.go:ForwardOf":            {},
	"gate_facts.go:ExecOf":               {},
	"gate_facts.go:RecordRetention":      {},
	"gate_facts.go:RunEnded":             {},
	"gate_facts.go:ConnGeneration":       {},
	"gate_facts.go:RunnerConnCurrent":    {"exec_run.go:openExecRun"},
	"gate_facts.go:RunnerCurrentFor":     {},
	"gate_facts.go:RecordDefault":        {},
	"gate_facts.go:Schedule":             {},
	"gate_facts.go:BoardPublishable":     {},
	"gate_facts.go:BoardReadable":        {},
	"gate_facts.go:BoardSubscribes":      {},
	"gate_facts.go:BoardPublishableBy":   {},
	"gate_facts.go:BoardGrantableBy":     {},
	"gate_facts.go:BoardSeqTopic":        {},
	"gate_facts.go:RunnerOwnsTask":       {},
	"gate_facts.go:LastRunner":           {},
	"gate_facts.go:DataPlaneGrantRunner": {},
	"gate_facts.go:AwaitsAnswer":         {},
	"gate_facts.go:BoardArchiveTopic":    {},
	// The wrappers one hop up.
	"session_start.go:StartQueuedSession": {"server.go:New"},
	"runner_keys_handler.go:runnersOnKey": {"runner_keys_handler.go:handleRunnerKeys", "runner_keys_handler.go:handleRunnerUnenroll"},
	"read_access.go:parentEntry":          {"list_rows.go:listOneRow", "task_handler.go:handleList"},
}

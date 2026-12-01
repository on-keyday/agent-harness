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
// implementations, and the accessors that take a gate value (server/read_access.go).
// A request handler is never listed: it reads through an accessor.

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
	"ActionStore.Get":                    {},
	"ActionStore.List":                   {},
	"ActionStore.actions":                {"actions.go:LoadActionStore"},
	"Board.ArchiveOf":                    {},
	"Board.ArchivePage":                  {},
	"Board.ArchivePageLive":              {},
	"Board.Archives":                     {},
	"Board.Contacts":                     {},
	"Board.Inbox":                        {},
	"Board.IsMember":                     {},
	"Board.ListRetained":                 {},
	"Board.ListRetracted":                {},
	"Board.ListSubscribers":              {},
	"Board.ListSubscriptions":            {},
	"Board.ListTopics":                   {},
	"Board.LookupSeq":                    {},
	"Board.Page":                         {},
	"Board.PageLive":                     {},
	"Board.ReplyParent":                  {},
	"Board.Retained":                     {},
	"Board.RetentionOf":                  {},
	"Board.RetractedCount":               {},
	"Board.RingFloor":                    {},
	"Board.Subscribes":                   {},
	"RecordStore.List":                   {},
	"RecordStore.Read":                   {},
	"RecordStore.Retention":              {},
	"RecordStore.RetentionOf":            {"gate_facts.go:RecordRetention"},
	"RecordStore.RunRetention":           {"server.go:serve"},
	"RecordStore.cfg":                    {"recordstore.go:SegmentLimit"},
	"RecordStore.closeSegmentFileLocked": {"recordstore.go:closeSegmentLocked"},
	"RecordStore.enforceCapsLocked":      {"recordstore.go:closeSegmentLocked"},
	"RecordStore.loadRun":                {"recordstore.go:NewRecordStore"},
	"RecordStore.mu":                     {"recordstore.go:Close", "recordstore.go:appendLocked", "recordstore.go:closeSegmentLocked", "recordstore.go:openSegmentLocked"},
	"RecordStore.runs":                   {"recordstore.go:Close", "recordstore.go:closeSegmentLocked", "recordstore.go:openSegmentLocked"},
	"RecordStore.runsOf":                 {"recordstore.go:NewRecordStore"},
	"RecordStore.saveMetaLocked":         {"recordstore.go:Close", "recordstore.go:closeSegmentLocked"},
	"RecordStore.segPath":                {"recordstore.go:openSegmentLocked"},
	"Registry.Candidates":                {"scheduler.go:Tick"},
	"Registry.Get":                       {"boardkey.go:identityOfConn", "chained_relay_handler.go:Handle", "gate_facts.go:RunnerConnCurrent", "session_start.go:StartQueuedSession"},
	"Registry.GetByConnectionID":         {"server.go:connInfoFor"},
	"Registry.GetByIdentity":             {"agent_wake.go:runnerForTask", "dispatch.go:OnCancel", "dispatch.go:resendCancelUntilFinished", "forward_datagram.go:relayForwardDatagram", "read_access.go:runnerOf", "readopt.go:readoptHeldTasks", "readopt.go:readoptTakes", "readopt.go:rebindHeldSessions", "runner_handler.go:Handle", "telemetry.go:fillEndpointDrops"},
	"Registry.GetLiveByIdentity":         {},
	"Registry.List":                      {"hold.go:RunHoldSequence", "read_access.go:runnersFor", "server.go:RegisteredRunners"},
	"Registry.TaskBound":                 {},
	"Registry.displaced":                 {"gate_facts.go:RunnerConnCurrent", "scheduler.go:Tick"},
	"Registry.isCurrentRunner":           {"gate_facts.go:RunnerCurrentFor"},
	"Registry.ownsTask":                  {"runner_handler.go:acceptTaskReport"},
	"RunnerKeyStore.List":                {},
	"RunnerKeyStore.Lookup":              {"psk.go:keyEnrolled", "read_access.go:runnersFor"},
	"RunnerKeyStore.Resolve":             {},
	"RunnerKeyStore.ResolveIn":           {},
	"RunnerKeyStore.keys":                {"runnerkeys.go:LoadRunnerKeyStore"},
	"ScheduleStore.BoundIDs":             {},
	"ScheduleStore.BoundTo":              {},
	"ScheduleStore.EarliestNext":         {"schedule_fire.go:fireDueSchedules", "schedule_fire.go:runSchedules"},
	"ScheduleStore.Get":                  {"gate_facts.go:Schedule"},
	"ScheduleStore.List":                 {"schedule_fire.go:fireDueSchedules", "schedule_fire.go:startSchedules"},
	"ScheduleStore.m":                    {"schedule_store.go:LoadScheduleStore"},
	"TaskStore.BackgroundDeadlines":      {"deadline_watch.go:runDeadlineWatcher"},
	"TaskStore.CheckSpawnLimits":         {},
	"TaskStore.CountByStatus":            {"server.go:serve"},
	"TaskStore.CredentialLive":           {"gate_facts.go:LiveRecord", "gate_facts.go:RecordCredentialIdentity", "server.go:handleConnection"},
	"TaskStore.DescendantCounts":         {},
	"TaskStore.Get":                      {"agent_handler.go:establishAgentIdentity", "agent_wake.go:runnerForTask", "dispatch.go:OnCancel", "dispatch.go:resendCancelUntilFinished", "gate_facts.go:LiveRecord", "gate_facts.go:RunEnded", "gate_facts.go:TaskExists", "hold.go:RunHoldSequence", "hold.go:captureHeldScreen", "hold.go:sweepHeldScreens", "read_access.go:parentEntry", "read_access.go:taskFor", "readopt.go:readoptHeldTasks", "readopt.go:rebindHeldSessions", "schedule_fire.go:fireScheduleChecked", "schedule_fire.go:scheduleTaskEvent", "schedule_fire.go:startSchedules", "scheduler.go:Tick", "server.go:SetBoard", "server.go:serve", "session_start.go:StartQueuedSession", "taskstore_reach.go:PeerCovers", "taskstore_reach.go:PeerGlobal"},
	"TaskStore.List":                     {"hold.go:expireHeldTasks", "read_access.go:visibleTasks", "readopt.go:readoptHeldTasks", "server.go:serve"},
	"TaskStore.Live":                     {},
	"TaskStore.PeekRepo":                 {},
	"TaskStore.QueuedTasks":              {"scheduler.go:Tick"},
	"TaskStore.SpawnStatus":              {},
	"TaskStore.mu":                       {"taskstore_reach.go:CapsOf", "taskstore_reach.go:CreatorOf", "taskstore_reach.go:HasChild", "taskstore_reach.go:Len"},
	"TaskStore.progressLines":            {"progress_snapshot.go:writeProgressSnapshot"},
	"TaskStore.restoreProgress":          {"progress_snapshot.go:loadProgressSnapshot"},
	"TaskStore.tasks":                    {"taskstore_reach.go:HasChild", "taskstore_reach.go:Len", "taskstore_reach.go:entry"},
	"execRegistry.countForTask":          {},
	"execRegistry.get":                   {"gate_facts.go:ExecOf"},
	"execRegistry.list":                  {"exec_run.go:DropExecRunsForConn", "forward_events.go:sweepExecStats"},
	"portForwardRegistry.get":            {"forward_datagram.go:relayForwardDatagram", "gate_facts.go:ForwardOf", "port_forward.go:handleRemoteForwardConn", "port_forward_list.go:handleForwardEnded", "telemetry.go:fillEndpointDrops"},
	"portForwardRegistry.list":           {"forward_events.go:runStatsSweeper", "forward_events.go:sweepForwardStats", "port_forward_list.go:DropPortForwardsForConn", "port_forward_list.go:DropRunnerStateForwards", "port_forward_list.go:reapTaskPortForwards"},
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
	"Board.PurgeTopic", "Board.Readable", "Board.RegisterTask", "Board.Registry",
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

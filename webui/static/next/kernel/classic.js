// The classic scripts' functions, by name (architecture spec §4.7).
//
// next/index.html loads these eleven files as classic <script>s, as the old page
// does. They only declare at load (reconnect.js:4 says so for its own; the
// old page's harness_env.mjs loads all of them into a vm before main.js), and
// a top-level `function` is a property of the global object, so each name
// below is read from globalThis. Only function declarations are listed: a
// top-level const is not on the global object.
//
// A name missing at load throws, listing every missing one. A feature calls
// a classic function through an import from here, never by its bare global
// name (kernel/structure_test.mjs, C1).

export const CLASSIC_FILES = {
  "reconnect.js": ["installWakeReconnect", "singleFlight", "previewStartFailure", "resumePanes", "retryTimedOutStart"],
  "lowbandwidth.js": ["lowBandwidthSetting"],
  "notify_models.js": ["notifySeenTracker", "notifyIdLabel"],
  "board.js": ["boardSendDefaults", "boardMinSeq", "boardComposeReplyDefault", "boardRowRemoval", "boardPatternLabel", "boardComposeTarget", "boardSendRequest", "boardSendResultLine", "boardOpenTopicName", "boardRetainMeta", "boardOlderCursor", "boardFlushResultLine", "boardArchiveResultLine", "boardTimeLabel", "boardRetainButtonLabel", "boardRetainResultLine"],
  "task_models.js": ["taskNowModel", "programStatusLine", "taskLifecycleModel", "taskProgramModel", "stateBadgeColor", "paneAboutText", "paneStateBadge", "resumeRegrantFlags", "sessionScopeFields", "conditionKindForCaps", "conditionEditRefusal", "conditionInputHint", "conditionForOverride", "orderedRowsModel", "treeNodeProgress", "watcherWaitsFor", "taskEventBanner", "canArmProgress", "watchChoices", "watchArm", "canClearProgress", "runnerRowModel", "runnerTasks", "runnerStatusColor", "composeRecordOption", "composePtyOption", "composeLayoutOption", "composeBoxesFromTask", "recordDownloadName", "transcriptDownloadName", "transcriptSheetModel", "recordSheetModel", "scheduleRowModel", "scheduleDetailModel", "taskScheduleModel", "taskEventRefreshes", "scheduleZoneOptions", "composeScheduleTokens", "scheduleEventRefresher", "scheduleFailureLine", "composeTabModel", "composeFormFor", "composeTargetOptions", "composeTargetPick", "resolveTaskIdInput", "taskResumeActionsModel", "resumeArgsModel", "extraArgsLabel", "parseDurationMs", "msDurationStr", "resumeDialogDefaults", "capBig", "capHas", "capOr", "capXor", "composeAuthoritySummary", "findTaskFresh", "resumeDialogRequest", "taskIdDialogModel", "latestLoad", "credentialRowModel", "credentialIssueTokens", "credentialSecretModel", "scheduleFormFromCompose"],
  "caps_request_models.js": ["capsRequestButtonLabel", "capsRequestGroups", "capsRequestActions", "capsRequestDecideTokens", "capsRequestForgetTokens", "capsRequestCountsLabel", "capsRequestEventLine", "capsRequestRefresher"],
  "issue_models.js": ["issueStateLabel", "issueActions", "issueRowModel", "issueDetailModel", "issueDecideRequest", "issueResumableTasks", "issueResumeRowLabel", "issueDeliverChoices", "issueNewTokens", "issueEditTokens", "taskIssueModel", "issueEventRefresher"],
  "admin_models.js": ["actionFormModel", "actionFormToObject", "actionFormRenameParam", "actionFormRemoveParam", "actionFormErrors", "actionFormSetElementIx", "actionFormSetElement", "actionRunModel", "actionRunValueSpecs", "conditionChecklistModel", "conditionFromChecklist", "toConditionModel", "conditionFromTo", "toItemsToAdd", "runnerConditionModel", "toggleRunnerItem", "shownRunnersModel", "toggleShownRunner", "agentConditionModel", "agentCondition", "toggleAgentItem", "forceStep", "enrollFormErrors", "dialFormErrors", "relayChoices", "formatUtcMinute", "runnerKeyRowModel", "runnerDialRowModel"],
  "cmdline.js": ["runVerbCommand", "tokenize", "argsLine", "agentLabel", "interactiveClosedNotice", "cmdResultToastText"],
  "files.js": ["previewShimSource", "injectPreviewShim", "previewFetchAnswerer", "isLikelyBinary", "hexDump", "cropBottomRow", "cropScrollTop", "cropDefault", "repoTail", "repoLabelIn", "triggerDownload", "pushBytesWithPrompts"],
  "graph.js": ["renderTaskTreeGraph", "renderConnTopology", "renderConnList", "renderTrsfTable", "renderTrsfTargets", "trsfTargetRows", "groupConnsByIP"],
};

const missing = [];
function need(name) {
  const fn = globalThis[name];
  if (typeof fn !== "function") missing.push(name);
  return fn;
}

// reconnect.js
export const installWakeReconnect = need("installWakeReconnect");
export const singleFlight = need("singleFlight");
export const previewStartFailure = need("previewStartFailure");
export const resumePanes = need("resumePanes");
export const retryTimedOutStart = need("retryTimedOutStart");
// lowbandwidth.js
export const lowBandwidthSetting = need("lowBandwidthSetting");
// notify_models.js
export const notifySeenTracker = need("notifySeenTracker");
export const notifyIdLabel = need("notifyIdLabel");
// board.js
export const boardSendDefaults = need("boardSendDefaults");
export const boardMinSeq = need("boardMinSeq");
export const boardComposeReplyDefault = need("boardComposeReplyDefault");
export const boardRowRemoval = need("boardRowRemoval");
export const boardPatternLabel = need("boardPatternLabel");
export const boardComposeTarget = need("boardComposeTarget");
export const boardSendRequest = need("boardSendRequest");
export const boardSendResultLine = need("boardSendResultLine");
export const boardOpenTopicName = need("boardOpenTopicName");
export const boardRetainMeta = need("boardRetainMeta");
export const boardOlderCursor = need("boardOlderCursor");
export const boardFlushResultLine = need("boardFlushResultLine");
export const boardArchiveResultLine = need("boardArchiveResultLine");
export const boardTimeLabel = need("boardTimeLabel");
export const boardRetainButtonLabel = need("boardRetainButtonLabel");
export const boardRetainResultLine = need("boardRetainResultLine");
// task_models.js
export const taskNowModel = need("taskNowModel");
export const programStatusLine = need("programStatusLine");
export const taskLifecycleModel = need("taskLifecycleModel");
export const taskProgramModel = need("taskProgramModel");
export const stateBadgeColor = need("stateBadgeColor");
export const paneAboutText = need("paneAboutText");
export const paneStateBadge = need("paneStateBadge");
export const resumeRegrantFlags = need("resumeRegrantFlags");
export const sessionScopeFields = need("sessionScopeFields");
export const conditionKindForCaps = need("conditionKindForCaps");
export const conditionEditRefusal = need("conditionEditRefusal");
export const conditionInputHint = need("conditionInputHint");
export const conditionForOverride = need("conditionForOverride");
export const orderedRowsModel = need("orderedRowsModel");
export const treeNodeProgress = need("treeNodeProgress");
export const watcherWaitsFor = need("watcherWaitsFor");
export const taskEventBanner = need("taskEventBanner");
export const canArmProgress = need("canArmProgress");
export const watchChoices = need("watchChoices");
export const watchArm = need("watchArm");
export const canClearProgress = need("canClearProgress");
export const runnerRowModel = need("runnerRowModel");
export const runnerTasks = need("runnerTasks");
export const runnerStatusColor = need("runnerStatusColor");
export const composeRecordOption = need("composeRecordOption");
export const composePtyOption = need("composePtyOption");
export const composeLayoutOption = need("composeLayoutOption");
export const composeBoxesFromTask = need("composeBoxesFromTask");
export const recordDownloadName = need("recordDownloadName");
export const transcriptDownloadName = need("transcriptDownloadName");
export const transcriptSheetModel = need("transcriptSheetModel");
export const recordSheetModel = need("recordSheetModel");
export const scheduleRowModel = need("scheduleRowModel");
export const scheduleDetailModel = need("scheduleDetailModel");
export const taskScheduleModel = need("taskScheduleModel");
export const taskEventRefreshes = need("taskEventRefreshes");
export const scheduleZoneOptions = need("scheduleZoneOptions");
export const composeScheduleTokens = need("composeScheduleTokens");
export const scheduleEventRefresher = need("scheduleEventRefresher");
export const scheduleFailureLine = need("scheduleFailureLine");
export const composeTabModel = need("composeTabModel");
export const composeFormFor = need("composeFormFor");
export const composeTargetOptions = need("composeTargetOptions");
export const composeTargetPick = need("composeTargetPick");
export const resolveTaskIdInput = need("resolveTaskIdInput");
export const taskResumeActionsModel = need("taskResumeActionsModel");
export const resumeArgsModel = need("resumeArgsModel");
export const extraArgsLabel = need("extraArgsLabel");
export const parseDurationMs = need("parseDurationMs");
export const msDurationStr = need("msDurationStr");
export const resumeDialogDefaults = need("resumeDialogDefaults");
export const capBig = need("capBig");
export const capHas = need("capHas");
export const capOr = need("capOr");
export const capXor = need("capXor");
export const composeAuthoritySummary = need("composeAuthoritySummary");
export const findTaskFresh = need("findTaskFresh");
export const resumeDialogRequest = need("resumeDialogRequest");
export const taskIdDialogModel = need("taskIdDialogModel");
export const latestLoad = need("latestLoad");
export const credentialRowModel = need("credentialRowModel");
export const credentialIssueTokens = need("credentialIssueTokens");
export const credentialSecretModel = need("credentialSecretModel");
export const scheduleFormFromCompose = need("scheduleFormFromCompose");
// issue_models.js
export const issueStateLabel = need("issueStateLabel");
export const issueActions = need("issueActions");
export const issueRowModel = need("issueRowModel");
export const issueDetailModel = need("issueDetailModel");
export const issueDecideRequest = need("issueDecideRequest");
export const issueResumableTasks = need("issueResumableTasks");
export const issueResumeRowLabel = need("issueResumeRowLabel");
export const issueDeliverChoices = need("issueDeliverChoices");
export const issueNewTokens = need("issueNewTokens");
export const issueEditTokens = need("issueEditTokens");
export const taskIssueModel = need("taskIssueModel");
export const issueEventRefresher = need("issueEventRefresher");
// caps_request_models.js
export const capsRequestButtonLabel = need("capsRequestButtonLabel");
export const capsRequestGroups = need("capsRequestGroups");
export const capsRequestActions = need("capsRequestActions");
export const capsRequestDecideTokens = need("capsRequestDecideTokens");
export const capsRequestForgetTokens = need("capsRequestForgetTokens");
export const capsRequestCountsLabel = need("capsRequestCountsLabel");
export const capsRequestEventLine = need("capsRequestEventLine");
export const capsRequestRefresher = need("capsRequestRefresher");
// admin_models.js
export const toConditionModel = need("toConditionModel");
export const conditionFromTo = need("conditionFromTo");
export const toItemsToAdd = need("toItemsToAdd");
export const runnerConditionModel = need("runnerConditionModel");
export const shownRunnersModel = need("shownRunnersModel");
export const agentConditionModel = need("agentConditionModel");
export const agentCondition = need("agentCondition");
export const toggleAgentItem = need("toggleAgentItem");
export const toggleShownRunner = need("toggleShownRunner");
export const toggleRunnerItem = need("toggleRunnerItem");
export const actionFormModel = need("actionFormModel");
export const actionFormToObject = need("actionFormToObject");
export const actionFormRenameParam = need("actionFormRenameParam");
export const actionFormRemoveParam = need("actionFormRemoveParam");
export const actionFormErrors = need("actionFormErrors");
export const actionFormSetElementIx = need("actionFormSetElementIx");
export const actionFormSetElement = need("actionFormSetElement");
export const actionRunModel = need("actionRunModel");
export const actionRunValueSpecs = need("actionRunValueSpecs");
export const conditionChecklistModel = need("conditionChecklistModel");
export const conditionFromChecklist = need("conditionFromChecklist");
export const forceStep = need("forceStep");
export const enrollFormErrors = need("enrollFormErrors");
export const dialFormErrors = need("dialFormErrors");
export const relayChoices = need("relayChoices");
export const formatUtcMinute = need("formatUtcMinute");
export const runnerKeyRowModel = need("runnerKeyRowModel");
export const runnerDialRowModel = need("runnerDialRowModel");
// cmdline.js
export const runVerbCommand = need("runVerbCommand");
export const tokenize = need("tokenize");
export const argsLine = need("argsLine");
export const agentLabel = need("agentLabel");
export const interactiveClosedNotice = need("interactiveClosedNotice");
export const cmdResultToastText = need("cmdResultToastText");
// files.js
export const previewShimSource = need("previewShimSource");
export const injectPreviewShim = need("injectPreviewShim");
export const previewFetchAnswerer = need("previewFetchAnswerer");
export const isLikelyBinary = need("isLikelyBinary");
export const hexDump = need("hexDump");
export const cropBottomRow = need("cropBottomRow");
export const cropScrollTop = need("cropScrollTop");
export const cropDefault = need("cropDefault");
export const repoTail = need("repoTail");
export const repoLabelIn = need("repoLabelIn");
export const triggerDownload = need("triggerDownload");
export const pushBytesWithPrompts = need("pushBytesWithPrompts");
// graph.js
export const renderTaskTreeGraph = need("renderTaskTreeGraph");
export const renderConnTopology = need("renderConnTopology");
export const renderConnList = need("renderConnList");
export const renderTrsfTable = need("renderTrsfTable");
export const renderTrsfTargets = need("renderTrsfTargets");
export const trsfTargetRows = need("trsfTargetRows");
export const groupConnsByIP = need("groupConnsByIP");

if (missing.length) {
  throw new Error(`kernel/classic.js: not loaded as classic scripts: ${missing.join(", ")}`);
}

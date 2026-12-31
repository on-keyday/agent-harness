package server

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/exec/frame"
	"github.com/on-keyday/objtrsf/objproto"
)

// toTaskInfo / toRunnerInfo copy a store entry into its wire struct field by
// field, by hand. Nothing makes the compiler notice when a new field is added to
// the entry + the wire struct but its assignment is forgotten — the field just
// stays zero and every operator surface silently shows a default. That is not
// hypothetical: BOTH mappers shipped exactly that bug on 2026-07-16
// (toRunnerInfo dropped AgentProfiles, so TUI/WebUI agent pickers could not
// offer codex; toTaskInfo dropped AgentProfile, so a task resumed under codex
// still displayed as claude). Reviews missed both — they checked that the field
// existed and that clients read it, never that the server wrote it.
//
// These tests fill EVERY field of the entry and then assert no field of the
// mapped wire struct is left zero. Add a field and forget the mapper → red.
// Anything legitimately zero must be named in the skip map WITH a reason, so the
// exemption is a deliberate, reviewable act rather than an oversight.

// bindingFieldSkips names the generated fields that carry TaskInfo's two
// server-filled bindings: the schedule's (schedule_present / schedule_id) and
// the issue's (issue_present / issue_id). They share one bit byte, and each id
// is a variant whose name is a regen counter (tmpNNN), so they are found by
// what changes when the bindings are set, not written down.
func scheduleFieldSkips(t *testing.T) map[string]string {
	t.Helper()
	var zero, bound protocol.TaskInfo
	bound.SetSchedulePresent(true)
	bound.SetScheduleId(protocol.ScheduleID{Id: [16]byte{1}})
	bound.SetIssuePresent(true)
	bound.SetIssueId(protocol.IssueID{Id: [16]byte{1}})
	zv, bv := reflect.ValueOf(zero), reflect.ValueOf(bound)
	skips := map[string]string{}
	for i := 0; i < zv.NumField(); i++ {
		// Printed, not Interface()d: the generated fields are unexported.
		if fmt.Sprintf("%+v", pointee(zv.Field(i))) != fmt.Sprintf("%+v", pointee(bv.Field(i))) {
			skips[zv.Type().Field(i).Name] = "schedule / issue binding (…_present, …_id): filled by the list handler from the schedule and issue stores, not from TaskEntry"
		}
	}
	if len(skips) != 3 {
		t.Fatalf("setting the bindings changes %d TaskInfo fields (%v), want 3 (shared bit byte, schedule id variant, issue id variant)", len(skips), skips)
	}
	return skips
}

// waitSelectorFieldSkips names the generated variant that carries
// wait_selector, found as the bindings are: the field besides WaitReason that
// changes when a lacks_root wait and its selector are set.
func waitSelectorFieldSkips(t *testing.T) map[string]string {
	t.Helper()
	var zero, waiting protocol.TaskInfo
	waiting.WaitReason = protocol.WaitReason_LacksRoot
	sel := protocol.RunnerSelector{Kind: protocol.RunnerSelectorKind_ByHostname}
	sel.SetHostname(protocol.Hostname{NameLen: 1, Name: []byte("h")})
	waiting.SetWaitSelector(sel)
	zv, wv := reflect.ValueOf(zero), reflect.ValueOf(waiting)
	skips := map[string]string{}
	for i := 0; i < zv.NumField(); i++ {
		name := zv.Type().Field(i).Name
		if name != "WaitReason" && fmt.Sprintf("%+v", pointee(zv.Field(i))) != fmt.Sprintf("%+v", pointee(wv.Field(i))) {
			skips[name] = "wait_selector: filled by the list handler with the wait reason, not from TaskEntry"
		}
	}
	if len(skips) != 1 {
		t.Fatalf("setting a lacks_root wait changes %d TaskInfo fields besides WaitReason (%v), want 1 (the wait_selector variant)", len(skips), skips)
	}
	return skips
}

func mergeSkips(a, b map[string]string) map[string]string {
	for k, v := range b {
		a[k] = v
	}
	return a
}

func assertNoZeroFields(t *testing.T, v any, skip map[string]string) {
	t.Helper()
	rv := reflect.ValueOf(v)
	rt := rv.Type()
	for key := range skip {
		if _, ok := rt.FieldByName(key); !ok {
			t.Errorf("%s: skip key %q names no field — a regenerated struct renamed it, or it is stale", rt.Name(), key)
		}
	}
	for i := 0; i < rv.NumField(); i++ {
		name := rt.Field(i).Name
		if reason, ok := skip[name]; ok {
			if reason == "" {
				t.Errorf("%s.%s is skipped without a reason — every exemption must be justified", rt.Name(), name)
			}
			continue
		}
		if rv.Field(i).IsZero() {
			t.Errorf("%s.%s is ZERO after mapping a fully-populated entry — the mapper forgot it "+
				"(add the assignment, or add it to the skip map with a reason)", rt.Name(), name)
		}
	}
}

// populatedTaskEntry sets every field toTaskInfo reads to a non-default value.
// The parent-row projection pin (parent_row_pin_test.go) starts from it too.
func populatedTaskEntry(now time.Time) TaskEntry {
	ec := int32(3)
	return TaskEntry{
		ID:            "00112233445566778899aabbccddeeff",
		RepoPath:      "/repo",
		Prompt:        "do it",
		Kind:          protocol.TaskKind_Interactive,
		Origin:        protocol.OperatorOn(protocol.ClientSurface_Tui),
		ResumedBy:     protocol.OperatorOn(protocol.ClientSurface_Cli),
		CreatorTaskID: protocol.TaskID{Id: [16]byte{1}},
		Capabilities:  protocol.Capability_All,
		// Non-default on purpose: the default scope is the ZERO TaskScope, so a
		// mapper that forgot Scope would still pass against authority.DefaultScope().
		// Every axis non-default on purpose: the pre-change reading is the ZERO
		// value of each new field, so a mapper that forgot one would still pass
		// against a scope that only set Base.
		Scope: authority.Scope{
			Base: protocol.ScopeBase_None, IDs: []string{"00112233445566778899aabbccddeeff"},
			VisBase: protocol.ScopeBase_Global, VisBasePresent: true,
			ExcludeSelf: true, VisIDs: []string{"aabbccddeeff00112233445566778899"},
			Overrides: []authority.ScopeOverride{{
				Caps: protocol.Capability_Cancel, Base: protocol.ScopeBase_None,
			}, {
				Caps: protocol.Capability_ForwardLocal, Base: protocol.ScopeBase_Global,
				Cond: portsOf(22, 22),
			}, {
				// An ActionSet-conditioned exec_run over the base's id, which
				// file_write also reaches: action_overlap is non-zero.
				Caps: protocol.Capability_ExecRun, Base: protocol.ScopeBase_None, ExcludeSelf: true,
				IDs:  []string{"00112233445566778899aabbccddeeff"},
				Cond: &authority.Condition{Kind: protocol.ConditionKind_ActionSet, Actions: [][16]byte{{1}}},
			}},
		},
		DelegateCaps:    protocol.Capability_FileRead,
		DelegateScope:   authority.Scope{Base: protocol.ScopeBase_None},
		SpawnDepth:      authority.LimitOf(2),
		MaxDescendants:  authority.LimitOf(5),
		AgentProfile:    "codex",
		ExtraArgs:       []string{"--toolchain=go", "--history-window"},
		Status:          protocol.TaskStatus_Running,
		AssignedTo:      testRunnerID("ws:127.0.0.1:8539-1"),
		WorktreeDir:     "/wt",
		ExecRunPlace:    protocol.ExecRunPlace_Sandbox,
		CreatedAt:       now,
		StartedAt:       &now,
		EndedAt:         &now,
		ExitCode:        &ec,
		ErrorMsg:        []byte("boom"),
		IsAttached:      true,
		SkillsInjected:  true,
		RingBufferBytes: 4096,
		HoldDeadline:    now.UnixNano(),
		Progress:        "stage 2",
		// A second old, so the server-computed age is non-zero too.
		ProgressAt:      now.Add(-time.Second).UnixNano(),
		Lifecycle:       protocol.LifecycleState_Waiting,
		LifecycleAt:     now.Add(-time.Second).UnixNano(),
		AuthoritySource: protocol.AuthoritySource_Cascade,
		AuthorityActor:  protocol.TaskID{Id: [16]byte{0x3f}},
		AuthorityAt:     now.Add(-time.Second),
		ParentChangedBy: protocol.TaskID{Id: [16]byte{0x5a}},
		ParentChangedAt: now.Add(-time.Second),
		RunMode:         protocol.RunMode_Background,
		Cond:            RunConditions{Deadline: time.Hour, TurnEnd: protocol.TurnEndSignal_Quiet, Quiet: time.Minute, Blocked: time.Minute, QueueTimeout: time.Minute},
		DeadlineAt:      now.Add(time.Hour).UnixNano(),
		QueueDeadlineAt: now.UnixNano(),
		EndReason:       protocol.EndReason_Deadline,
		CancelledBy:     protocol.TaskID{Id: [16]byte{0x4e}},
		Run:             3,
		NoPTY:           true,
		// The credential fields, set on an interactive entry on purpose: the
		// mapper copies them whatever the kind (they are zero on any other).
		ExpiresAt:  now.Add(time.Hour),
		LastUsedAt: now.Add(-time.Minute),
		Name:       "nightly",
		Owner:      protocol.TaskID{Id: [16]byte{0x6b}},
		IsUser:     true,
		UsageAt:    now.UnixNano(),
		Usage: []UsageRow{{Host: "h", Agent: "claude", State: uint8(protocol.TaskUsageStatus_Measured), Incomplete: true, ReadAt: 1,
			Total: UsageCounts{5, 4, 3, 2, 1}, Subagents: UsageCounts{1, 1, 1, 1, 1}, Cost: &UsageCost{MicroUSD: 7, Partial: true}}},
	}
}

func TestToTaskInfoMapsEveryField(t *testing.T) {
	info := toTaskInfo(populatedTaskEntry(time.Now()), nil)
	assertNoZeroFields(t, info, mergeSkips(map[string]string{
		// Live-session telemetry: not part of the entry→wire copy. The list
		// handler fills these from the session registry after toTaskInfo.
		"LastOutputAt": "filled by the list handler from live session state, not from TaskEntry",
		// The byte holding parent_changed_by_hidden (a list-time redaction, set
		// by the list handler like authority_actor_hidden) and its reserved
		// bits: nothing on the entry to copy. The name is the generated one;
		// a regeneration that renames it fails this test, which is the cue.
		"tmp13328": "parent_changed_by_hidden is set by the list handler; the rest is reserved",
		// Computed when a listing is built, from Registry.Candidates (A-D14);
		// there is nothing on the entry to copy.
		"WaitReason":   "computed by the list handler from the registry, not from TaskEntry",
		"OutputIdleMs": "filled by the list handler from live session state, not from TaskEntry",
		// Same family as the two above: read off the live SessionMux at List
		// time. Deliberately not stored — the observer set of an ended session
		// is not a fact that survives it, so there is nothing for a mapper from
		// TaskEntry to copy.
		"Viewers":   "filled by the list handler from the live SessionMux, not from TaskEntry",
		"Cowriters": "filled by the list handler from the live SessionMux, not from TaskEntry",
		// Same family again: counted at List time from the server's exec
		// registry. An exec dies with its caller, so there is nothing about it
		// for a TaskEntry to hold.
		"ExecCount": "filled by the list handler from the exec registry, not from TaskEntry",
		// The window title is read off the live SessionMux's screen at List
		// time and never stored, like the counters above.
		"TitleLen": "filled by the list handler from the live SessionMux, not from TaskEntry",
		"Title":    "filled by the list handler from the live SessionMux, not from TaskEntry",
		// The program's OSC 7501 report is read off the same screen model as
		// the title, and is live-only for the same reason.
		"ProgramState":  "filled by the list handler from the live SessionMux, not from TaskEntry",
		"ProgramKind":   "filled by the list handler from the live SessionMux, not from TaskEntry",
		"ProgramMsgLen": "filled by the list handler from the live SessionMux, not from TaskEntry",
		"ProgramMsg":    "filled by the list handler from the live SessionMux, not from TaskEntry",
		// Counted at List time over the whole store, like ExecCount: a
		// property of the tree, not of one entry.
		"Descendants": "filled by the list handler from TaskStore.DescendantCounts, not from TaskEntry",
		// The schedule a task is bound to (pillar S) is skipped through
		// scheduleFieldSkips: the binding lives in the schedule store, not on
		// the TaskEntry, so the list handler fills it (Task 4).
	}, mergeSkips(scheduleFieldSkips(t), waitSelectorFieldSkips(t))))
	// The reflect sweep above CANNOT see bit-packed fields: is_attached and
	// skills_injected share one unexported byte, so setting either makes the
	// struct field non-zero and a forgotten mapping for the other passes
	// unnoticed. Every u1 in TaskInfo therefore needs its own assertion here.
	if !info.IsAttached() {
		t.Error("TaskInfo.IsAttached is false after mapping IsAttached:true — the mapper forgot it")
	}
	if !info.SkillsInjected() {
		t.Error("TaskInfo.SkillsInjected is false after mapping SkillsInjected:true — the mapper forgot it")
	}
	if !info.NoPty() {
		t.Error("TaskInfo.NoPty is false after mapping NoPTY:true — the mapper forgot it")
	}
	// The conditioned marker is a bit inside an override, out of the sweep's
	// reach; the body travels beside it (grant conditions C6).
	if len(info.Overrides) != 3 || info.Overrides[0].Conditioned() || !info.Overrides[1].Conditioned() || !info.Overrides[2].Conditioned() {
		t.Errorf("TaskInfo override markers wrong: %+v", info.Overrides)
	}
	if len(info.GrantConditions) != 2 || info.GrantConditions[0].Caps != protocol.Capability_ForwardLocal ||
		info.GrantConditions[1].Caps != protocol.Capability_ExecRun {
		t.Errorf("TaskInfo.GrantConditions = %+v, want the forward_local and exec_run bodies", info.GrantConditions)
	}
}

func TestToRunnerInfoMapsEveryField(t *testing.T) {
	now := time.Now()
	e := RunnerEntry{
		ID:               tcid("ws:127.0.0.1:8539-1"),
		Identity:         testRunnerID("ws:127.0.0.1:8539-1"),
		Hostname:         "host1",
		GOOS:             "linux",
		Build:            testRunnerBuild("0123456789abcdef0123456789abcdef01234567", true),
		AllowedRoots:     []string{"/repo"},
		MaxTasks:         8,
		AgentBin:         "claude",
		AgentProfiles:    []string{"claude", "codex"},
		SkillsInjected:   true,
		RootModes:        []protocol.TaskWorkMode{{}},
		RootsFileError:   "roots file: bad",
		AgentsFileError:  "agents file: bad",
		EditRoots:        true,
		RemoteEdit:       true,
		Key:              ed25519.PublicKey(bytes.Repeat([]byte{0x5a}, ed25519.PublicKeySize)),
		Link:             protocol.RunnerLink_Via,
		LinkRecord:       9,
		LinkVia:          testRunnerID("ws:127.0.0.1:8540-2"),
		LinkTarget:       "wss://h/ws",
		Bound:            map[string]struct{}{"000000000000000000000000000000a1": {}},
		ActiveTasks:      map[string]struct{}{"00112233445566778899aabbccddeeff": {}},
		ConnectedAt:      now,
		LastTaskActivity: now,
		Conn:             &fakeConn{id: buildTestCID("ws:127.0.0.1:8539-1")},
		HostStats:        func() *protocol.HostStats { hs := testHostStats(1, 1); return &hs }(),
		// Older than now, so the age the row carries is not zero.
		HostStatsAt:  now.Add(-5 * time.Second),
		HostCPU:      testCPUUsage(5, 95),
		HostCPUAt:    now.Add(-5 * time.Second),
		Machine:      new(protocol.MachineKind_Kvm),
		DirectSocket: true, Observer: "out.example:8540",
	}
	info := toRunnerInfo(e)
	skip := updaterArmSkip(info)
	for k, v := range map[string]string{
		// RunnerStatus_Idle is the zero value, and an entry with capacity is
		// legitimately Idle — a non-zero assertion cannot say anything here.
		"Status": "RunnerStatus_Idle is the zero value; Status() is covered by its own tests",
		// The label belongs to the enrollment store and can change with a
		// re-enroll, so the list handler reads it there at List time.
		"KeyLabelLen": "filled by the list handler from the enrollment store, not from RunnerEntry",
		"KeyLabel":    "filled by the list handler from the enrollment store, not from RunnerEntry",
		"Serves":      "filled by the list handler from the enrollment store, as the caller may read it (servedOwners.shownTo)",
	} {
		skip[k] = v
	}
	assertNoZeroFields(t, info, skip)
}

// updaterArmSkip names RunnerInfo's generated storage for the updater and
// last-update arms, which runnersFor fills from every connected runner's
// update targets and the server's update records (no single RunnerEntry holds
// them; TestRunnersForSetsTheUpdater and TestUpdateEndedIsRecorded cover
// them): the unexported fields that are zero in info and set once they are.
func updaterArmSkip(info protocol.RunnerInfo) map[string]string {
	probe := info
	probe.SetUpdaterPresent(true)
	probe.SetUpdater(protocol.RunnerKeyUser{})
	probe.SetLastUpdatePresent(true)
	probe.SetLastUpdate(protocol.RunnerUpdateRecord{})
	probe.SetMaintenancePresent(true)
	probe.SetMaintenance(protocol.MaintenanceInfo{})
	skip := map[string]string{}
	a, b := reflect.ValueOf(info), reflect.ValueOf(probe)
	for i := 0; i < a.NumField(); i++ {
		f := a.Type().Field(i)
		if !f.IsExported() && a.Field(i).IsZero() && !b.Field(i).IsZero() {
			skip[f.Name] = "the updater / last-update / maintenance arms: filled by runnersFor, not from one RunnerEntry"
		}
	}
	return skip
}

// TestPortForwardInfoMapsEveryField is the same completeness guard for
// portForwardInfo (server/port_forward_list.go), the third hand-written
// entry→wire mapper in this package alongside toTaskInfo/toRunnerInfo above.
func TestPortForwardInfoMapsEveryField(t *testing.T) {
	pf := &portForward{
		forwardID:  42,
		direction:  protocol.PortForwardDirection_Remote,
		taskIDHex:  "00112233445566778899aabbccddeeff",
		runnerID:   testRunnerID("ws:127.0.0.1:8539-1"),
		clientCID:  objproto.MustParseConnectionID("ws:127.0.0.1:9-1"),
		caller:     protocol.OperatorOn(protocol.ClientSurface_Cli),
		bindAddr:   "127.0.0.1",
		bindPort:   8080,
		targetHost: "db.internal",
		targetPort: 5432,
		// InProcess (1), not the zero value OsSocket (0), so a forgotten
		// mapping shows up as ZERO rather than being indistinguishable from a
		// correctly-mapped OsSocket.
		clientEndpoint: protocol.ClientEndpointKind_InProcess,
		// Udp (1) and Forwarded (1) rather than the zero values Tcp/Splice, for
		// the same reason clientEndpoint is InProcess above: a forgotten mapping
		// has to show up as ZERO instead of passing as a correctly-mapped
		// default.
		protocolKind: protocol.ForwardProtocol_Udp,
		route:        protocol.DataPlaneRoute_Forwarded,
		conns:        map[uint64]connBytes{},
	}
	// The traffic counters are atomics, which a struct literal cannot fill and
	// the reflect sweep above therefore cannot see as "populated". Drive them
	// through the real methods, so this guard tests the MAPPING rather than
	// being satisfied by a literal that skipped them.
	pf.openConn()
	pf.noteBytes(protocol.ForwardTapDirection_ToTarget, 1024)
	pf.noteBytes(protocol.ForwardTapDirection_FromTarget, 4096)
	pf.addTap(newForwardTap(nil, protocol.ForwardTapFilter_Both, 0))
	// Same treatment for the datagram counters. Each drop cause is driven
	// separately: they are three fields and one call would leave two of them
	// zero, which is exactly the forgotten-mapping shape this guard exists for.
	pf.noteMaxDatagramSize(1169)
	pf.noteDatagramDrop(dropOversize)
	pf.noteDatagramDrop(dropCongestion)
	pf.noteDatagramDrop(dropQueue)

	info := portForwardInfo(pf)
	const link = "present only on an ip row; TestPortForwardInfoMapsLink covers it"
	const uncounted = "absent on a route the server does not read: it has nothing to count there; the splice row below has them"
	assertNoZeroFields(t, info, mergeSkips(linkArmSkip(info, link), map[string]string{"Counters": uncounted, "CounterCount": uncounted}))

	pf.route = protocol.DataPlaneRoute_Splice
	info = portForwardInfo(pf)
	assertNoZeroFields(t, info, mergeSkips(linkArmSkip(info, link), map[string]string{"Route": "splice is 0; the forwarded row above carries one"}))
}

// linkArmSkip names PortForwardInfo's generated storage for the `if protocol ==
// ip` arm -- an unexported field whose generated name changes on every regen --
// so a row that legitimately has no link can say so without spelling it.
func linkArmSkip(info protocol.PortForwardInfo, reason string) map[string]string {
	skip := map[string]string{}
	rt := reflect.TypeOf(info)
	for i := 0; i < rt.NumField(); i++ {
		if !rt.Field(i).IsExported() {
			skip[rt.Field(i).Name] = reason
		}
	}
	return skip
}

// TestPortForwardInfoMapsLink: an ip row carries its link on the listing, and
// the arm is the only place it can go.
func TestPortForwardInfoMapsLink(t *testing.T) {
	cfg, err := protocol.NewIpLinkConfig(netip.MustParsePrefix("10.200.0.1/30"), netip.MustParseAddr("10.200.0.2"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mtu = protocol.IpLinkBaseMTU // told from a field left out
	pf := &portForward{forwardID: 7, direction: protocol.PortForwardDirection_Link,
		protocolKind: protocol.ForwardProtocol_Ip, link: &cfg}
	info := portForwardInfo(pf)
	got := info.Link()
	if got == nil || got.PrefixLen != 30 || got.Mtu != cfg.Mtu || string(got.RunnerAddr) != string(cfg.RunnerAddr) {
		t.Fatalf("Link() = %+v, want %+v", got, cfg)
	}
	if _, err := info.EncodeCopy(nil); err != nil {
		t.Fatalf("an ip row must encode: %v", err)
	}
}

// WhoAmIResponse is built by hand in the Whoami dispatch case, with the same
// exposure as toTaskInfo: a field added to the wire struct and forgotten at the
// build site round-trips as its zero and every client shows a default. That is
// not hypothetical either — Scope was added to the schema and left unpopulated
// here, and the symptom was `whoami` printing no scope for a task that had one.
//
// This asserts the handler fills every field, using a confined principal so
// nothing is legitimately zero. The principal is a credential task, the one
// kind for which principal_kind and credential_expires_at are both non-zero.
func TestWhoamiResponseMapsEveryField(t *testing.T) {
	h, _, c, _, _ := scopeFixture(t)
	// A grandchild: non-zero principal AND non-zero creator.
	_, pub := newCredentialKey(t)
	child, err := h.Tasks.CreateCredential(hexToTaskID(t, c), protocol.CallerOf(protocol.CallerKind_Agent), authority.Grant{Caps: protocol.Capability_Spawn | protocol.Capability_ExecRun | protocol.Capability_FileWrite, Scope: authority.Scope{
		Base: protocol.ScopeBase_None,

		VisBase: protocol.ScopeBase_Global, VisBasePresent: true, ExcludeSelf: true,
		VisIDs: []string{"aabbccddeeff00112233445566778899"},
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_Spawn, Base: protocol.ScopeBase_None}, {
			Caps: protocol.Capability_ForwardLocal, Base: protocol.ScopeBase_Global,
			Cond: portsOf(22, 22),
		}, {
			// action_overlap: file_write and an ActionSet-conditioned exec_run
			// both reach the principal itself.
			Caps: protocol.Capability_ExecRun, Base: protocol.ScopeBase_Subtree,
			Cond: &authority.Condition{Kind: protocol.ConditionKind_ActionSet, Actions: [][16]byte{{1}}},
		}, {
			Caps: protocol.Capability_FileWrite, Base: protocol.ScopeBase_Subtree,
		}},
	}, DelegateCaps: protocol.Capability_FileRead, DelegateScope: authority.Scope{Base: protocol.ScopeBase_None},
		SpawnDepth: authority.LimitOf(2), MaxDescendants: authority.LimitOf(5)},
		pub, time.Now().Add(time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	// Owned by a user, so owner and owner_name are non-zero.
	alice := addUser(t, h, "alice")
	h.Tasks.tasks[child].Owner = taskIDFromHex(alice)
	// One task under the principal, so descendants and the room are non-zero.
	h.Tasks.Create("/r", "ggc", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Credential),
		hexToTaskID(t, child), "", protocol.RunnerSelector{}, nil, authority.Grant{}, "")

	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9960-1")}
	if st := h.RecordCredentialIdentity(conn.ConnectionID(), conn, hexToTaskID(t, child), protocol.ClientSurface_Cli, pub); st != protocol.ClientHelloStatus_Ok {
		t.Fatalf("RecordCredentialIdentity: %v", st)
	}
	// The server's build, which a test binary does not carry: `go test` stamps
	// no vcs info and passes no -ldflags, so reading it from the process would
	// make this guard vacuous for those two fields. Set here so the assertion
	// below is about the handler having COPIED them, which is the exposure this
	// test is for.
	h.ServerRevision = "ad55e3f52700aaad9b8b441657df90dce7cb6614"
	h.ServerDirty = true
	h.ServerOrder = testBuildOrder(3974, true)

	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Whoami, RequestId: 1}}
	req.SetWhoami(protocol.WhoAmIRequest{})
	h.Handle(conn, encodeTaskControlRequest(t, req))

	resp := lastTaskControlResponse(t, conn)
	w := resp.Whoami()
	if w == nil {
		t.Fatalf("no whoami response (kind %v)", resp.Kind)
	}
	assertNoZeroFields(t, *w, map[string]string{})
	// Marker only: whoami is an inline datagram, so the body never rides it
	// (grant conditions C6).
	if len(w.Overrides) != 4 || !w.Overrides[1].Conditioned() || !w.Overrides[2].Conditioned() || w.Overrides[3].Conditioned() {
		t.Errorf("whoami override markers = %+v, want forward_local and exec_run marked", w.Overrides)
	}
	if w.ActionOverlap != protocol.Capability_FileWrite {
		t.Errorf("whoami action_overlap = %s, want file_write", w.ActionOverlap)
	}
}

// ExecRunInfo is built by hand in execRunInfo, the same exposure as
// portForwardInfo: a field added to the wire struct and forgotten at the build
// site round-trips as zero and every surface shows a default.
func TestExecRunInfoMapsEveryField(t *testing.T) {
	e := &execRun{
		execID:    4,
		taskIDHex: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		argv:      []string{"cat"},
		clientCID: objproto.MustParseConnectionID("ws:127.0.0.1:1-1"),
		caller:    protocol.OperatorOn(protocol.ClientSurface_Tui),
		pty:       true,
		action:    &execAction{id: [16]byte{1}, revision: 2, name: "deploy"},
	}
	e.startedAt = time.Now()
	// Counters are atomics a literal cannot fill: drive them through the
	// real path, one channel each, so a forgotten mapping shows up as zero.
	for _, typ := range []frame.FrameType{frame.FrameType_Stdin, frame.FrameType_Stdout, frame.FrameType_Stderr} {
		e.observeFrame(typ, []byte("x"))
	}
	e.addTap(newExecTap(nil, protocol.ExecTapFilter_All, 0))
	assertNoZeroFields(t, execRunInfo(e), map[string]string{})
}

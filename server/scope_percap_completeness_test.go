package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Per-KIND coverage is the route table's (routes_test.go): a new
// TaskControlKind has no route until someone says what it names. This file is
// the other axis, and it opened when scope stopped being one value per task.
//
// A capability whose target is never resolved for it resolves through the BASE
// scope instead, silently — the override an operator wrote for that bit is
// simply not consulted, and nothing anywhere says so. That is invisible in
// exactly the way the per-kind gap was: the code compiles, the tests pass, and
// the authority is quietly wider than the grant.
//
// So every grantable bit is classified here, and the classification is checked
// against the source rather than trusted.
type capTargetKind int

const (
	// capResolvedLiteral: some dispatch site passes this capability to
	// inScope / scopeSet / authorize by name.
	capResolvedLiteral capTargetKind = iota
	// capResolvedVia: the site passes a variable or helper call instead,
	// because the bit is chosen at runtime (direction, mode, which of two
	// bits the caller holds) or comes from authority. The expression is named
	// so the check has something to look for. When it is
	// requiredCentral(protocol.TaskControlKind_X), the check also asks
	// authority whether X's central bit IS this bit, which a literal could
	// not prove either.
	capResolvedVia
	// capNoTargetResolution: the bit gates a KIND rather than a target task,
	// so there is nothing to resolve. Requires a reason.
	capNoTargetResolution
	// capResolvedByRoute: the gate resolves it, as the scope bit of a
	// task-bearing route (routes.go) -- authority.ScopeBit's answer for some
	// request of that kind, else its CentralCap. Checked against the route
	// table, not the source.
	capResolvedByRoute
)

type capTargetClass struct {
	kind   capTargetKind
	route  protocol.TaskControlKind // capResolvedByRoute
	via    string                   // capResolvedVia: the expression that carries it
	reason string                   // capNoTargetResolution: why the bit names no task
}

var capTargetClasses = map[protocol.Capability]capTargetClass{
	protocol.Capability_Cancel: {kind: capResolvedByRoute, route: protocol.TaskControlKind_Cancel},
	protocol.Capability_Spawn: {
		kind:   capNoTargetResolution,
		reason: "creating a task names no existing one; resuming is the resume bits'",
	},
	// A resume target is allowed through ANY held resume bit whose own scope
	// covers it (gate.Principal.ResumeTargetAllowed walks the bits; the server
	// reaches it through RequireResumeTarget, which returns the permit), so no
	// line names either bit. By name would be unsound anyway: the scan matches
	// substrings, and Capability_Resume is a prefix of Capability_ResumeExact.
	protocol.Capability_Resume:      {kind: capResolvedVia, via: ".RequireResumeTarget("},
	protocol.Capability_ResumeExact: {kind: capResolvedVia, via: ".RequireResumeTarget("},
	protocol.Capability_Prune:       {kind: capResolvedVia, via: "requiredCentral(protocol.TaskControlKind_PruneTasks)"},

	// Chosen at runtime, so passed as a variable rather than by name.
	protocol.Capability_FileRead:          {kind: capResolvedByRoute, route: protocol.TaskControlKind_ListFiles},
	protocol.Capability_FileWrite:         {kind: capResolvedByRoute, route: protocol.TaskControlKind_OpenFileTransfer},
	protocol.Capability_ForwardLocal:      {kind: capResolvedByRoute, route: protocol.TaskControlKind_OpenPortForward},
	protocol.Capability_ForwardRemote:     {kind: capResolvedByRoute, route: protocol.TaskControlKind_RegisterPortForward},
	protocol.Capability_ForwardLocalHost:  {kind: capResolvedByRoute, route: protocol.TaskControlKind_OpenPortForward},
	protocol.Capability_ForwardRemoteHost: {kind: capResolvedByRoute, route: protocol.TaskControlKind_RegisterPortForward},
	protocol.Capability_ForwardLink:       {kind: capResolvedByRoute, route: protocol.TaskControlKind_RegisterPortForward},

	// forward_tap names a FORWARD, which resolves to the task that owns it, and
	// the handler passes the bit to inScope. Not capNoTargetResolution:
	// a forward VISIBLE through the visibility rank may still belong to a task outside
	// the caller's action scope, which is the same distinction kill_port_forward
	// draws one line above.
	protocol.Capability_ForwardTap: {kind: capResolvedVia, via: "requiredCentral(protocol.TaskControlKind_OpenForwardTap)"},
	// exec_tap names an EXEC, which resolves to the task that owns it; the
	// handler passes the bit to inScope.
	protocol.Capability_ExecTap: {kind: capResolvedVia, via: "requiredCentral(protocol.TaskControlKind_OpenExecTap)"},

	// The attach modes are three powers; the scope that binds one is the
	// MODE's own bit, not whichever stronger bit satisfied the check.
	protocol.Capability_ExecView:    {kind: capResolvedByRoute, route: protocol.TaskControlKind_AttachSession},
	protocol.Capability_ExecCowrite: {kind: capResolvedByRoute, route: protocol.TaskControlKind_AttachSession},
	protocol.Capability_ExecControl: {kind: capResolvedByRoute, route: protocol.TaskControlKind_AttachSession},

	// The two exec place bits name a task in both of their requests:
	// open_exec_run carries a task id and its host flag picks the bit
	// (authority.ExecPlaceCap), and exec_run_kill carries an exec id that
	// resolves to one (gate.Principal.RequireExec, which this scan does not
	// read).
	protocol.Capability_ExecRun:  {kind: capResolvedByRoute, route: protocol.TaskControlKind_OpenExecRun},
	protocol.Capability_ExecHost: {kind: capResolvedByRoute, route: protocol.TaskControlKind_OpenExecRun},

	// exec_resize rides an attach, but its target is checked against its OWN
	// scope when the attach decides whether the observer's resizes are honoured
	// (gate.Principal.ResizeAllowed), so --scope-for exec_resize narrows it.
	protocol.Capability_ExecResize: {kind: capResolvedVia, via: ".ResizeAllowed("},
	// Issuing names no task; re-key resolves its target, the credential task,
	// through this bit's scope, among the caller's own descendants
	// (credential-tasks D18): gate.Principal.RequireRekey.
	protocol.Capability_CredentialIssue: {kind: capResolvedVia, via: ".RequireRekey("},
	// A task moves only a strict descendant in this bit's scope, under itself
	// or a descendant of itself: gate.Principal.RequireReparent.
	protocol.Capability_Reparent: {kind: capResolvedVia, via: ".RequireReparent("},
	protocol.Capability_ActionAdmin: {
		kind:   capNoTargetResolution,
		reason: "an action is server configuration, not a task; an edit's per-holder gate (C11) uses the editor's resume and exec_run scopes, not this bit's",
	},
	protocol.Capability_WorktreeMode: {
		kind:   capNoTargetResolution,
		reason: "choosing a task's layout on create names no task; on a resume the task is reached through the resume scope (roots-file spec D11)",
	},
	protocol.Capability_RunnerView: {
		kind:   capNoTargetResolution,
		reason: "it shows runners, which no task scope contains: held, every runner or the ones its runner_set condition names; not held, none (runner-view spec D1, runner-view condition spec V1)",
	},
	protocol.Capability_WorkspaceView: {
		kind:   capNoTargetResolution,
		reason: "a workspace copy is the operator's stored text, not a task; no task owns it, so the bit is the whole gate (workspace-server-copy spec W3)",
	},
	protocol.Capability_WorkspaceEdit: {
		kind:   capNoTargetResolution,
		reason: "as workspace_view: pushing, removing or renaming a copy names no task (workspace-server-copy spec W3)",
	},
	protocol.Capability_ServerMaint: {
		kind:   capNoTargetResolution,
		reason: "it acts on the server, which no task scope contains: there is one server (maintenance-operations spec D9)",
	},
	protocol.Capability_HostLog: {
		kind:   capNoTargetResolution,
		reason: "a host's process log mixes every task on that host and cannot be scoped to a subset of tasks (pillar C, G19)",
	},
	protocol.Capability_Notify: {
		kind:   capNoTargetResolution,
		reason: "a notification names no task; its origin is stamped from the sender",
	},
	// notify_view reads the notifications from the tasks in its own scope:
	// gate.Principal.NotifyView, for the JOIN, each publish and the backlog.
	protocol.Capability_NotifyView: {kind: capResolvedVia, via: ".NotifyView("},
	// The dial verbs resolve the scope against the binding of the key a record
	// dials, with the bit's host_set condition (runner_admin by scope, R1, R3);
	// a single dial-runner needs the reach unrestricted (R9).
	protocol.Capability_RunnerAdmin: {kind: capResolvedVia, via: ".DialReach("},
	// The key verbs and kick resolve the scope against a key's binding
	// (bound enrollment, C1), through enrollReach.
	protocol.Capability_RunnerEnroll: {kind: capResolvedVia, via: "requiredCentral(protocol.TaskControlKind_RunnerEnroll)"},
	// runner maint / update resolve the scope against the runner key's binding,
	// with the bit's runner_op_set condition (runner-maint-bit spec).
	protocol.Capability_RunnerMaint: {kind: capResolvedVia, via: ".MaintReach("},
	// Editing a runner's roots resolves the scope against its key's binding.
	protocol.Capability_RunnerEdit: {kind: capResolvedVia, via: "requiredCentral(protocol.TaskControlKind_RunnerRootsEdit)"},
	protocol.Capability_BoardPersist: {
		kind:   capNoTargetResolution,
		reason: "board retain names a TOPIC, which the task hierarchy does not contain; a task caller is bounded by the board reach check instead",
	},
	protocol.Capability_BoardObserve: {
		kind: capNoTargetResolution,
		reason: "the agentboard is keyed by topic, which the task hierarchy does not " +
			"contain, so no task scope can bound it -- see the 2026-08-20 design §8a",
	},
	// purge's topic verbs (board purge / retract and their thread forms) name a
	// TOPIC, which no task scope bounds; board clear-contacts names a TASK and
	// passes the bit to inScope.
	protocol.Capability_BoardPurge: {kind: capResolvedVia, via: "requiredCentral(protocol.TaskControlKind_BoardContactsClear)"},
	protocol.Capability_BoardSend: {
		kind:   capNoTargetResolution,
		reason: "board_send names a board TOPIC, for the same reason as board_observe",
	},
	// board_peer opens the chat.<id> of tasks in its target set (reach spec
	// D16); the board's reach source resolves it through authority.ActionSet by name.
	protocol.Capability_BoardPeer: {kind: capResolvedLiteral},
	// board_member names the task it subscribes or joins; gate.RequireBoardMember
	// checks that task against this bit's own scope.
	protocol.Capability_BoardMember: {kind: capResolvedVia, via: ".RequireBoardMember("},
	// The record bits name the task whose record they act on; the handlers
	// check that task against the bit's own scope (and its exclude_self).
	// recordBit is chosen by the request's direction (keep, switch).
	protocol.Capability_RecordPersist: {kind: capResolvedVia, via: "recordBit"},
	protocol.Capability_RecordDelete:  {kind: capResolvedVia, via: "recordBit"},
	// transcript_read names the task whose transcripts are read; the handler
	// checks that task against the bit's own scope (pillar B). One handler
	// serves list and get, so the kind is the request's.
	protocol.Capability_TranscriptRead: {kind: capResolvedByRoute, route: protocol.TaskControlKind_TranscriptList},
	// schedule names the task whose reach decides who may act on a schedule —
	// its bound task, else its creator — and the task a verb binds; the handler
	// checks both against this bit's own scope (pillar S, S-D17).
	// Resolved in the gate against the schedule's target (gate/schedule_read.go).
	protocol.Capability_ScheduleEdit: {kind: capResolvedVia, via: ".ScheduleManaged("},
	// An issue is reached through its filer, in the bit's own scope, as a
	// schedule is through its target (gate/issue_reach.go). Not an exemption:
	// these two were once classified as naming no task, and their reach was a
	// hand-built subtree map that no scope override could widen.
	protocol.Capability_IssueEdit:   {kind: capResolvedVia, via: ".IssueActReach("},
	protocol.Capability_IssueDecide: {kind: capResolvedVia, via: ".IssueActReach("},
	// issue_view only reads: its scope is, with the other issue bits', the whole
	// read reach (gate.Principal.IssueReadReach over the issue's filer).
	protocol.Capability_IssueView:   {kind: capResolvedVia, via: "authority.IssueViewCap"},
	protocol.Capability_ScheduleRun: {kind: capResolvedVia, via: ".ScheduleRunReached("},
}

// serverSources concatenates the package's non-test sources, which is what the
// classification is checked against.
func serverSources(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	var sb strings.Builder
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Clean(name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		sb.Write(b)
	}
	return sb.String()
}

// resolutionCallLines returns every source line that resolves a target set:
// the handler's inScope / scopeSet, and authority.ActionSet, which the board's reach
// source calls from a task rather than a connection (reach spec D16).
func resolutionCallLines(src string) []string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		if strings.Contains(line, ".inScope(") || strings.Contains(line, ".scopeSet(") ||
			strings.Contains(line, "authority.ActionSet(") ||
			// The same resolutions on a gate.Principal.
			strings.Contains(line, ".InScope(") || strings.Contains(line, ".ActionSet(") ||
			strings.Contains(line, ".ActionSetWith(") || strings.Contains(line, ".Authorize(") ||
			strings.Contains(line, ".AuthorizeObject(") || strings.Contains(line, ".InScopeIgnoringCondition(") ||
			strings.Contains(line, ".ResumeTargetAllowed(") || strings.Contains(line, ".ResizeAllowed(") ||
			// The same resolutions returning a permit (authz gate P2a).
			strings.Contains(line, ".RequireObject(") || strings.Contains(line, ".RequireUnconditioned(") ||
			strings.Contains(line, ".RequireRekey(") || strings.Contains(line, ".RequireResumeTarget(") ||
			strings.Contains(line, ".RequireReparent(") ||
			strings.Contains(line, ".RunnerReach(") || strings.Contains(line, ".DialReach(") || strings.Contains(line, ".MaintReach(") ||
			strings.Contains(line, ".ScheduleManaged(") ||
			strings.Contains(line, ".ScheduleRunReached(") || strings.Contains(line, ".RequireBoardMember(") ||
			strings.Contains(line, ".NotifyView(") || strings.Contains(line, ".IssueActReach(") || strings.Contains(line, ".IssueReadReach(") {
			out = append(out, line)
		}
	}
	return out
}

func TestEveryCapabilityDeclaresHowItsTargetIsResolved(t *testing.T) {
	for _, bit := range GrantableCapsForTest() {
		if _, ok := capTargetClasses[bit]; !ok {
			t.Errorf("%s is not classified in capTargetClasses — say how its target is "+
				"resolved, or why it names no task. An unclassified bit resolves through "+
				"the base scope and ignores its own override, silently", bit)
		}
	}
}

func TestCapabilityTargetClassesMatchTheSource(t *testing.T) {
	lines := resolutionCallLines(serverSources(t))
	if len(lines) == 0 {
		t.Fatal("found no inScope/scopeSet call sites — the scan is broken, not the code")
	}
	appears := func(needle string) bool {
		for _, l := range lines {
			if strings.Contains(l, needle) {
				return true
			}
		}
		return false
	}

	for bit, class := range capTargetClasses {
		switch class.kind {
		case capResolvedLiteral:
			if !appears("protocol."+bit.String()) && !appears(capConstName(bit)) {
				t.Errorf("%s is classified as resolved by name, but no inScope/scopeSet "+
					"call passes it", bit)
			}
		case capResolvedVia:
			if class.via == "" {
				t.Errorf("%s: capResolvedVia with no expression named", bit)
				continue
			}
			if !appears(class.via) {
				t.Errorf("%s is classified as resolved via %q, but no inScope/scopeSet "+
					"call mentions it — the indirection moved or went away",
					bit, class.via)
			}
			if k, ok := centralKindNamed(class.via); ok {
				if c, _ := authority.CentralCap(k); c != bit {
					t.Errorf("%s is resolved via %s, whose central bit is %v", bit, class.via, c)
				}
			}
		case capResolvedByRoute:
			if !routeResolves(t, class.route, bit) {
				t.Errorf("%s is classified as resolved by the %v route, but that route's scope bit is never it", bit, class.route)
			}
		case capNoTargetResolution:
			if class.reason == "" {
				t.Errorf("%s: exempted without a reason — every exemption must be justified", bit)
			}
			// The exemption goes stale the moment some verb under the bit starts
			// naming a task: purge sat here as "names a TOPIC" after board
			// clear-contacts began passing it to inScope.
			if appears("protocol."+bit.String()) || appears(capConstName(bit)) {
				t.Errorf("%s is classified as naming no task, but a target resolution "+
					"passes it — reclassify it", bit)
			}
		}
	}
}

// GrantableCapsForTest enumerates the single-bit capabilities, derived from
// Capability_All rather than a second hand-written list -- a copy would be one
// more thing to forget when a bit is added.
func GrantableCapsForTest() []protocol.Capability {
	var out []protocol.Capability
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		if protocol.Capability_All&bit != 0 {
			out = append(out, bit)
		}
	}
	return out
}

// capConstName is the Go identifier for a bit, for source scanning: the wire
// name is snake_case ("exec_view") while the constant is CamelCase.
func capConstName(c protocol.Capability) string {
	parts := strings.Split(c.String(), "_")
	var sb strings.Builder
	sb.WriteString("Capability_")
	for _, p := range parts {
		if p == "" {
			continue
		}
		sb.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	return sb.String()
}

// centralKindNamed reads X out of "requiredCentral(protocol.TaskControlKind_X)".
func centralKindNamed(via string) (protocol.TaskControlKind, bool) {
	name, ok := strings.CutPrefix(via, "requiredCentral(protocol.TaskControlKind_")
	if !ok {
		return 0, false
	}
	name = strings.TrimSuffix(name, ")")
	for k := protocol.TaskControlKind(0); k <= protocol.TaskControlKind_TaskRename; k++ {
		if k.String() == name {
			return k, true
		}
	}
	return 0, false
}

// routeResolves reports whether kind's route is task-bearing and the gate scopes
// some request of it through bit.
func routeResolves(t *testing.T, kind protocol.TaskControlKind, bit protocol.Capability) bool {
	t.Helper()
	h := newTestHandler(t)
	rt, ok := h.routes()[kind]
	if !ok {
		return false
	}
	helds := []protocol.Capability{protocol.Capability_All}
	helds = append(helds, GrantableCapsForTest()...)
	for _, v := range authority.Variants(kind) {
		req := withBody(t, v, protocol.TaskID{Id: [16]byte{1}})
		if _, bears := rt.Target.TaskOf(req); !bears {
			return false
		}
		for _, held := range helds {
			b, ok := authority.ScopeBit(req, held)
			if !ok {
				b, ok = authority.CentralCap(kind)
			}
			if ok && b == bit {
				return true
			}
		}
	}
	return false
}

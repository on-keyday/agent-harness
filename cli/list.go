package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// ActivityBusyThreshold aliases the wire-shared busy/idle cut so existing
// cli callers keep compiling; see protocol.ActivityBusyThreshold for the
// basis and the server-side counterpart (the task_activity event watcher).
const ActivityBusyThreshold = protocol.ActivityBusyThreshold

// ActivityStr renders the busy/idle badge for a live interactive session
// from the server-computed idle age (TaskInfo.output_idle_ms; caller must
// have checked last_output_at > 0). Shared by the CLI `ls` renderer and the
// TUI task table. Takes the wire value, NOT a locally-derived age: client
// and server run on different hosts and clock skew would distort a local
// now()-timestamp derivation.
func ActivityStr(outputIdleMs uint64) string {
	idle := time.Duration(outputIdleMs) * time.Millisecond
	if idle < ActivityBusyThreshold {
		return "busy"
	}
	if idle >= time.Minute {
		return fmt.Sprintf("idle:%dm", int(idle/time.Minute))
	}
	return fmt.Sprintf("idle:%ds", int(idle/time.Second))
}

// AgeStr renders a server-computed age in ms as "12m ago" / "30s ago" /
// "3h ago". Takes the wire value for the reason ActivityStr does.
func AgeStr(ageMs uint64) string {
	d := time.Duration(ageMs) * time.Millisecond
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	case d >= time.Minute:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	}
	return fmt.Sprintf("%ds ago", int(d/time.Second))
}

// ProgressStr is the task's self-reported line with its age, as
// `progress="…" (12m ago)`, or "" when the task has never written one. A
// cleared line prints as `progress="" (…)`: the quotes are what tell it apart
// from a task that literally wrote "(cleared)". Shared by the CLI `ls` row and
// the TUI.
func ProgressStr(t *protocol.TaskInfo) string {
	if t.ProgressAt == 0 {
		return ""
	}
	return fmt.Sprintf("progress=%q (%s)", string(t.Progress), AgeStr(t.ProgressAgeMs))
}

// TitleStr is the live window title as `title="…"`, printed whenever the task
// has a live terminal — empty included, since "untitled" is a measurement —
// and "" when it has none.
func TitleStr(t *protocol.TaskInfo) string {
	if !t.LiveTerminal() {
		return ""
	}
	return fmt.Sprintf("title=%q", string(t.Title))
}

// Snapshot queries the server for all runners + recent tasks and returns the
// decoded ListResultBody. The wire response carries only a stream id; the
// body is read from the trsf send-stream the server opens (so the payload
// fits within UDP path MTU regardless of how many tasks the server holds).
//
// Both the human-readable List and the TUI/webui code paths share this
// helper so the RoundTripTaskControl + stream-decode logic exists in exactly
// one place.
func (c *Client) Snapshot(ctx context.Context) (*protocol.ListResultBody, error) {
	return c.SnapshotFinished(ctx, verb.FinishedDefault)
}

// SnapshotFinished is Snapshot carrying at most finished finished tasks
// (ListQuery.finished_limit; verb.FinishedAll for every one). A caller that
// reasons over a task's whole history -- caps audit / reach / what-if, which
// count an ended task because a resume brings its recorded caps back -- asks
// for all of it; a listing a person reads takes the default.
func (c *Client) SnapshotFinished(ctx context.Context, finished uint32) (*protocol.ListResultBody, error) {
	return c.snapshotQuery(ctx, protocol.ListQuery{FinishedLimit: finished})
}

// SnapshotTask is a List naming one task (ListQuery.task_id): that task's row
// if the caller may see it, and no runners. ok is false when no row came back.
func (c *Client) SnapshotTask(ctx context.Context, id protocol.TaskID) (row protocol.TaskInfo, ok bool, err error) {
	body, err := c.snapshotQuery(ctx, protocol.ListQuery{TaskId: id})
	if err != nil {
		return protocol.TaskInfo{}, false, err
	}
	for _, t := range body.Tasks {
		if t.Id == id {
			return t, true, nil
		}
	}
	return protocol.TaskInfo{}, false, nil
}

func (c *Client) snapshotQuery(ctx context.Context, q protocol.ListQuery) (*protocol.ListResultBody, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(q)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	lr := resp.List()
	if lr == nil {
		return nil, fmt.Errorf("expected List response, got kind=%v", resp.Kind)
	}
	if lr.StreamId == 0 {
		return nil, fmt.Errorf("server returned no stream id (could not allocate)")
	}
	st := waitForReceiveStream(ctx, c.Transport(), trsf.StreamID(lr.StreamId))
	if st == nil {
		return nil, fmt.Errorf("list stream %d not visible after response", lr.StreamId)
	}
	var raw []byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, eof, err := st.ReadDirect(64 * 1024)
		if err != nil {
			return nil, fmt.Errorf("list stream read: %w", err)
		}
		if len(data) > 0 {
			raw = append(raw, data...)
		}
		if eof {
			break
		}
	}
	body := &protocol.ListResultBody{}
	if err := body.DecodeExact(raw); err != nil {
		return nil, fmt.Errorf("decode ListResultBody (%d bytes): %w", len(raw), err)
	}
	return body, nil
}

// List queries the server for all runners + recent tasks and writes a human-
// readable summary to out. Method form: callable repeatedly without re-dialing.
func (c *Client) List(ctx context.Context, out io.Writer, finished uint32) error {
	lr, names, err := c.snapshotForLs(ctx, finished)
	if err != nil {
		return err
	}
	renderList(lr, c.listWanted(ctx).with(names), out)
	return nil
}

// ListTree is the --tree counterpart of List: the same snapshot, ordered by
// the creator link. Reuses List's renderer for the row bodies, so the two views
// differ only in ordering and the leading gutter.
func (c *Client) ListTree(ctx context.Context, out io.Writer, finished uint32) error {
	lr, names, err := c.snapshotForLs(ctx, finished)
	if err != nil {
		return err
	}
	renderListTree(lr, c.listWanted(ctx).with(names), out)
	return nil
}

// ListJSON is the --json counterpart of List: it snapshots the server and writes
// a single JSON object ({"runners":[...],"tasks":[...]}) to out. A single object
// (rather than JSON Lines) keeps the two heterogeneous lists in one jq-navigable
// document, and empty lists render as [] (not null) so `.runners | length` never
// errors.
func (c *Client) ListJSON(ctx context.Context, out io.Writer, finished uint32) error {
	lr, names, err := c.snapshotForLs(ctx, finished)
	if err != nil {
		return err
	}
	renderListJSON(lr, c.listWanted(ctx).with(names), out)
	return nil
}

// ListOrdered snapshots the server and writes `ls --order o` (asJSON: the
// --json form, each row carrying its group).
func (c *Client) ListOrdered(ctx context.Context, out io.Writer, o TaskOrder, asJSON bool, finished uint32) error {
	lr, names, err := c.snapshotForLs(ctx, finished)
	if err != nil {
		return err
	}
	w := c.listWanted(ctx).with(names)
	if asJSON {
		renderListJSONOrdered(lr, w, out, o, time.Now())
	} else {
		renderListOrdered(lr, w, out, o, time.Now())
	}
	return nil
}

// SessionListJSON snapshots the server and writes one JSON object per line
// (JSON Lines) for each interactive session — the `session ls` output. Each
// row shares `ls --json`'s task vocabulary plus is_attached/ring_buffer_bytes.
func (c *Client) SessionListJSON(ctx context.Context, out io.Writer) error {
	lr, err := c.Snapshot(ctx)
	if err != nil {
		return err
	}
	renderSessionsJSON(lr, out)
	return nil
}

// listWanted is what `ls` knows of pending caps requests
// (2026-12-10-caps-request-design.md D13): each task's pending bits, or the
// error that kept the list from being read. The zero value is a list read
// with nothing pending.
type listWanted struct {
	bits map[string]protocol.Capability
	err  error
	// names are the listing's users, for user= and serves=.
	names UserNames
}

func (w listWanted) with(names UserNames) listWanted {
	w.names = names
	return w
}

// listWanted reads the caps-request list for `ls`. The list answers every
// caller (a task sees its own entries and those it could decide), so an error
// here is a transport failure or a server that predates the list; `ls` still
// prints and says the column is unknown (listWanted.line).
func (c *Client) listWanted(ctx context.Context) listWanted {
	rows, _, err := c.CapsRequestList(ctx)
	if err != nil {
		return listWanted{err: err}
	}
	return listWanted{bits: CapsRequestWanted(rows)}
}

func (w listWanted) of(t *protocol.TaskInfo) protocol.Capability {
	return w.bits[hex.EncodeToString(t.Id.Id[:])]
}

// line is the human forms' last line when the list could not be read: a row
// without wanted= then means "not known", not "nothing pending". "" otherwise.
func (w listWanted) line() string {
	if w.err == nil {
		return ""
	}
	return fmt.Sprintf("wanted: unknown, the caps-request list was not read (%v)", w.err)
}

// renderListTail is the last lines of every human `ls` form.
func renderListTail(lr *protocol.ListResultBody, w listWanted, out io.Writer) {
	fmt.Fprintf(out, "  %s\n", FinishedLine(lr))
	if l := w.line(); l != "" {
		fmt.Fprintf(out, "  %s\n", l)
	}
}

// renderList writes a human-readable summary of a ListResult to out.
// Extracted for testability: tests can construct a ListResult directly without
// a live server and call renderList to verify the rendered columns.
func renderList(lr *protocol.ListResultBody, w listWanted, out io.Writer) {
	runnerByID := renderListRunners(lr, w, out)
	fmt.Fprintln(out, "TASKS")
	if len(lr.Tasks) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	levels := TaskLevels(lr.Tasks)
	for _, t := range lr.Tasks {
		fmt.Fprintf(out, "  %s\n", taskLine(t, runnerByID, w.of(&t), levels.Of(&t), w.names))
	}
	renderListTail(lr, w, out)
}

// FinishedLine is the last line of every human `ls` form: how many finished
// tasks the list holds and how many older ones the bound left out. Printed
// with a zero too -- "none left out" is what tells the reader the list is
// the whole history, which a missing line could not.
func FinishedLine(lr *protocol.ListResultBody) string {
	listed := 0
	for i := range lr.Tasks {
		if protocol.FinishedStatus(lr.Tasks[i].Status) {
			listed++
		}
	}
	if lr.FinishedOmitted == 0 {
		return fmt.Sprintf("finished: %d listed, none older left out", listed)
	}
	return fmt.Sprintf("finished: %d listed, %d older left out (ls --finished all)", listed, lr.FinishedOmitted)
}

// RunnersWithheldNote is what every surface shows in place of an empty runner
// list the server withheld (ListResultBody.runners_withheld): the caller lacks
// runner_view, which is not the same answer as "no runner is connected"
// (runner-view spec D7).
const RunnersWithheldNote = "not shown: needs runner_view"

// RunnersLimitedNote is what every surface shows beside a runner list whose
// caller's runner_view is conditioned to named runners
// (ListResultBody.runners_limited): others may be connected and are not
// counted (runner-view condition spec V5). Shown whether or not the list has
// rows.
const RunnersLimitedNote = "only the runners your runner_view names are shown"

// writeRunnersLimited prints RunnersLimitedNote under the RUNNERS head.
func writeRunnersLimited(lr *protocol.ListResultBody, out io.Writer) {
	if lr.RunnersLimited() {
		fmt.Fprintln(out, "  ("+RunnersLimitedNote+")")
	}
}

// writeServerHostLine is the server's own machine, first in the RUNNERS
// section, in the runner rows' form: its build (rev=, never elided), its
// machine (HostReading.Fields), then its maintenance operations and their
// records. Printed when the listing carries any of them: a server older than
// all, a caller without runner_view and a list naming one task carry none.
func writeServerHostLine(lr *protocol.ListResultBody, out io.Writer) {
	h := ServerHostReading(lr)
	if !h.Reported() && !lr.ServerMaintenancePresent() && !lr.ServerBuildPresent() {
		return
	}
	line := "  server  rev=" + ServerRevisionStr(lr, 12)
	if h.Reported() {
		line += "  " + h.Fields()
	}
	if lr.ServerMaintenancePresent() {
		line += maintRowSuffix(lr.ServerMaintenance(), true)
	}
	// Its place in the history, which the runner rows' vs-server= is counted
	// from; "unknown" when the server reported none. Last on the line.
	line += "  commit=" + ServerBuildIn(lr).CommitToken()
	fmt.Fprintln(out, line)
}

// RunnersEmptyLabel is the line a runner section shows when it has no rows.
func RunnersEmptyLabel(withheld bool) string {
	if withheld {
		return "(" + RunnersWithheldNote + ")"
	}
	return "(none)"
}

// renderListRunners writes the RUNNERS section and returns the runners by id,
// which the task rows use to show each task's runner.
func renderListRunners(lr *protocol.ListResultBody, w listWanted, out io.Writer) map[string]protocol.RunnerInfo {
	fmt.Fprintln(out, "RUNNERS")
	writeRunnersLimited(lr, out)
	writeServerHostLine(lr, out)
	if len(lr.Runners) == 0 {
		fmt.Fprintln(out, "  "+RunnersEmptyLabel(lr.RunnersWithheld()))
	}
	for _, r := range lr.Runners {
		roots := RunnerRootLabels(r)
		fmt.Fprintf(out, "  %s  host=%s  os=%s  rev=%s  vs-server=%s  tasks=%d/%d  %s  %s  roots=%s  key=%s  binding=%s  serves=%s  link=%s  id=%s  cid=%s%s\n",
			runnerStatusStr(r.Status),
			string(r.Hostname),
			RunnerGOOSStr(r.Goos),
			RunnerRevisionStr(r, 12),
			RunnerBuildRelation(r, lr).Token(),
			len(r.ActiveTasks),
			r.MaxTasks,
			RunnerHostReading(r).Fields(),
			agentProfilesStr(r.AgentProfiles, string(r.AgentBin)),
			strings.Join(roots, ","),
			RunnerKeyStr(r),
			BindingLabel(r.Bound),
			ServesLabel(r.Serves, w.names),
			RunnerLinkStr(r)+runnerLinkTargetSuffix(r)+RunnerLinkRelaySuffix(r),
			r.Id.Hex(),
			RunnerCIDStr(r.Cid),
			"  remote_edit="+RunnerRemoteEditStr(r)+"  file_and_forward_routes="+RunnerDataRoutesStr(r)+"  routes="+RunnerRoutesStr(r)+runnerFileErrorSuffix(r)+maintRowSuffix(r.Maintenance(), false),
		)
	}

	// Index runners by ConnID string so each task can show its runner's agent.
	runnerByID := make(map[string]protocol.RunnerInfo, len(lr.Runners))
	for _, r := range lr.Runners {
		runnerByID[r.Id.Hex()] = r
	}
	return runnerByID
}

// renderListOrdered is `ls --order MODE`: renderList with the task rows
// ordered by OrderTasks and a `== label (n) ==` header before each labelled
// group.
func renderListOrdered(lr *protocol.ListResultBody, w listWanted, out io.Writer, o TaskOrder, now time.Time) {
	runnerByID := renderListRunners(lr, w, out)
	fmt.Fprintln(out, "TASKS")
	if len(lr.Tasks) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	levels := TaskLevels(lr.Tasks)
	for _, g := range OrderTasks(lr.Tasks, o, now) {
		if g.Label != "" {
			fmt.Fprintf(out, "  == %s (%d) ==\n", g.Label, len(g.Tasks))
		}
		for _, t := range g.Tasks {
			fmt.Fprintf(out, "  %s\n", taskLine(t, runnerByID, w.of(&t), levels.Of(&t), w.names))
		}
	}
	renderListTail(lr, w, out)
}

// renderListJSONOrdered is `ls --json --order MODE`: the tasks in OrderTasks'
// order, each with its group label (empty for the unlabelled modes).
func renderListJSONOrdered(lr *protocol.ListResultBody, w listWanted, out io.Writer, o TaskOrder, now time.Time) {
	var tasks []protocol.TaskInfo
	var groups []string
	for _, g := range OrderTasks(lr.Tasks, o, now) {
		for _, t := range g.Tasks {
			tasks = append(tasks, t)
			groups = append(groups, g.Label)
		}
	}
	ordered := *lr
	ordered.Tasks = tasks
	renderListJSONGroups(&ordered, w, out, groups)
}

// CredentialColumns are the row's credential fields: a credential's expiry
// and last use (`unknown` while the server has not seen it since it started —
// zero is a reading, never elided), and the task's name when it has one (D21:
// any kind). Gated on the kind and on the name existing, never on a value.
// Exported for the WebUI's task row, which appends the same words.
func CredentialColumns(t *protocol.TaskInfo) string {
	s := ""
	if t.Kind == protocol.TaskKind_Credential {
		s += "  expires=" + CredentialExpiryLabel(t)
	}
	if len(t.Name) > 0 {
		s += "  name=" + taskNameText(t.Name)
	}
	if t.Kind == protocol.TaskKind_Credential {
		s += "  last_used=" + CredentialLastUsedLabel(t)
	}
	return s
}

// taskLine renders one task row without its leading indent. Extracted from
// renderList so the flat listing and the --tree listing cannot drift into two
// different column sets: the tree only prepends a gutter to this.
//
// wanted is the task's pending caps-request bits (listWanted.of), printed as
// wanted= only when there are some: the column answers "is this task waiting
// on me for a bit", and a row with none pending has no request to name.
//
// level is the task's TaskLevel within the listing, nil when the caller holds
// no task set to count it in: level= is then absent, never 0, which is a root.
func taskLine(t protocol.TaskInfo, runnerByID map[string]protocol.RunnerInfo, wanted protocol.Capability, level *TaskLevel, names UserNames) string {
	// Prefer the task's own resolved agent profile (which can differ from
	// its runner's default AgentBin on a multi-profile runner or after a
	// cross-agent resume); fall back to the runner descriptor for tasks
	// predating the field.
	//
	// Both arms go through agentStr so the "+skills" marker rides along. It
	// once did not: the AgentProfile arm concatenated the name directly, and
	// since every live task carries a profile, the marker vanished from every
	// task row while surviving on the (now unreachable) runner-lookup arm.
	// The task's own bit is the one to read here — a confined caller receives
	// no runners at all, so runnerByID is empty for exactly the audience the
	// marker is for.
	agent := ""
	if len(t.AgentProfile) > 0 {
		agent = "  " + agentStr(string(t.AgentProfile), t.SkillsInjected())
	} else if r, ok := runnerByID[t.AssignedTo.Hex()]; ok {
		agent = "  " + agentStr(string(r.AgentBin), r.SkillsInjected())
	}
	// exit= / err= render only when meaningful so the common rows stay
	// short: exit= for a finished task with a non-zero code, err= for a
	// server- or runner-recorded failure reason (e.g. runner_disconnected
	// — which marks a resumable task, not a dead one).
	suffix := ""
	if t.EndedAt > 0 && t.ExitCode != 0 {
		suffix += fmt.Sprintf("  exit=%d", t.ExitCode)
	}
	if len(t.ErrorMessage) > 0 {
		suffix += fmt.Sprintf("  err=%q", string(t.ErrorMessage))
	}
	resumedBy := ""
	if t.ResumedBy.Kind != protocol.CallerKind_Unspecified {
		resumedBy = "  resumed_by=" + t.ResumedBy.Label()
	}
	// The schedule this task is bound to (pillar S). Gated on the binding
	// existing, never on its value. An id8 like by=: the full id is in
	// `ls --json` and `schedule ls`.
	sched := ""
	if h := TaskScheduleHex(&t); h != "" {
		sched = "  schedule=" + h[:8]
	}
	// The issue whose decision started this task: the same gate and shape.
	if h := TaskIssueHex(&t); h != "" {
		sched += "  issue=" + h[:8]
	}
	sched += CredentialColumns(&t)
	act := ""
	if t.LastOutputAt > 0 {
		act = "  act=" + ActivityStr(t.OutputIdleMs)
	}
	if p := ProgressStr(&t); p != "" {
		act += "  " + p
	}
	if l := LifecycleStr(&t); l != "" {
		act += "  " + l
	}
	if p := ProgramStr(&t); p != "" {
		act += "  " + p
	}
	if ti := TitleStr(&t); ti != "" {
		act += "  " + ti
	}
	if r := RunStr(&t); r != "" {
		act += "  " + r
	}
	// Observers on the live session, split by what they can do. Printed
	// whenever the task HAS a session, zeros included — never elided on the
	// value. A row that omits the pair when it happens to be 0 makes "nobody is
	// watching" and "this row does not report watchers" look identical, which is
	// the ambiguity every other field on this line was fixed to avoid. Row width
	// is not worth reintroducing it.
	//
	// The pair is independent of Detached: only the CONTROL attach moves that
	// status, so a task watched through the WebUI preview reads Detached with a
	// non-zero count.
	obs := ""
	if t.Status == protocol.TaskStatus_Running || t.Status == protocol.TaskStatus_Detached {
		obs = fmt.Sprintf("  cowrite=%d viewer=%d", t.Cowriters, t.Viewers)
		// Whether the live terminal is being recorded (pillar A, A-D22),
		// both answers printed, as the pair above.
		if t.LiveTerminal() {
			rec := "off"
			if t.Recording() {
				rec = "on"
			}
			obs += "  rec=" + rec
		}
	}
	// Commands running in the task's WORKTREE, which is a different subject
	// from the session above: a task that ended with uncommitted work keeps its
	// tree and can still be exec'd there on the host (exec_host), so this is
	// NOT gated on a live session.
	// Printed unconditionally, zero included, for the same reason the pair above
	// is — 0 is a measurement and absence is not.
	execs := fmt.Sprintf("  execs=%d", t.ExecCount)
	// Where an exec through exec_run runs for this task, every value printed
	// ("unknown" included) once the task has started a run.
	if p := TaskExecRunPlace(&t); p != "" {
		execs += "  exec_run=" + p
	}
	// The tokens the task used, once a runner has reported (TaskTokens): 0 is
	// printed, no report prints nothing.
	if s := TaskTokens(t.Usage); s != "" {
		execs += "  tok=" + s
	}
	createdBy := ""
	if t.CreatorTaskId.Id != ([16]byte{}) {
		createdBy = "  by=" + hex.EncodeToString(t.CreatorTaskId.Id[:])[:8]
	}
	caps := "  caps=" + CapsLabel(t.Capabilities)
	// Always printed, subtree included. This row used to elide the default to
	// save width, which made "this task is scoped to its subtree" and "this row
	// does not report scope" look the same — the WebUI row, the TUI detail popup
	// and both JSON forms had already dropped that exception; only this line
	// still carried it. Scope is half of a task's authority and is never absent.
	caps += "  scope=" + ScopeLabel(t.Scope)
	// Overrides are appended only when present: the base scope is half a task's
	// authority and is never absent, while a narrowing that is not there has
	// nothing to report. A row with no "+" carries no per-capability rule.
	if ov := OverridesLabel(t.Overrides); ov != "" {
		caps += " +" + ov
	}
	if wanted != 0 {
		caps += "  wanted=" + CapsLabel(wanted)
	}
	// The grant conditions on those overrides (grant conditions C4), in the
	// spelling --grant-condition takes; a marker whose body this listing does
	// not carry reads "(condition unknown)", never as unconditioned (C7).
	if cl := ConditionsLabel(t.Overrides, t.GrantConditions); cl != "" {
		caps += "  conditions=" + cl
	}
	// An action is only as narrow as the files it reads: warn when this grant
	// can also change them (grant conditions spec, § Surfaces).
	if w := ActionOverlapLabel(t.ActionOverlap); w != "" {
		caps += "  " + w
	}
	if w := AgentsUnboundLabel(AgentsUnbound(t.Capabilities, t.Scope, t.Overrides)); w != "" {
		caps += "  " + w
	}
	// The delegation bound: what this task may write onto the tasks it
	// grants to. Always printed, the default (none / subtree) included — a
	// supervisor that may hand down nothing is exactly what an operator scans
	// this row for.
	caps += "  delegate=" + CapsLabel(t.DelegateCaps) + " delegate-scope=" + ScopeLabel(t.DelegateScope)
	// The spawn limits and the subtree's record count, unbounded included:
	// "no limit here" is what an operator checks before handing out spawn.
	caps += "  spawn-depth=" + authority.LimitLabel(t.SpawnDepth) + " max-descendants=" + authority.LimitLabel(t.MaxDescendants) +
		" descendants=" + strconv.FormatUint(uint64(t.Descendants), 10)
	// How far below a root the task sits; not spawn-depth (TaskLevelHelp).
	if level != nil {
		caps += " level=" + level.String()
	}
	// Who wrote that authority. Always printed, `unknown` included, for the
	// reason scope is.
	caps += "  granter=" + AuthorityLabel(t)
	// Who moved the parent link (caps set-parent), only for a task that was
	// moved: unlike scope, "never moved" is an absence, not a measurement.
	if l := ParentChangedLabel(t); l != "" {
		caps += "  reparent=" + l
	}
	// The kind column is fixed-width; a one-shot run's longer label pushes
	// only its own row's repo= right.
	// The current run's per-task agent args, none included: "this task was
	// opened without args" is what an operator checks before resuming it
	// (TaskInfo.extra_args; specs/2026-11-29-resume-agent-args-design.md).
	caps += "  extra-args=" + ExtraArgsLabel(t.ExtraArgs.AsStrings())
	return fmt.Sprintf("%s  %s  %-11s  repo=%s  from=%s%s%s%s%s%s%s%s%s%s  prompt=%q%s",
		taskIDStr(t.Id.Id[:]),
		taskStatusStr(t.Status),
		KindLabel(&t),
		string(t.RepoPath),
		t.Origin.Label(),
		userColumn(t.Owner, names),
		agent,
		resumedBy,
		sched,
		act,
		obs,
		execs,
		createdBy,
		caps,
		string(t.Prompt),
		suffix,
	)
}

// renderListTree is `ls --tree`: the same rows as renderList, ordered by the
// creator link and prefixed with a gutter. It exists because `by=<8hex>` makes
// a reader reconstruct the hierarchy in their head, and past a couple of
// levels nobody does that reliably.
//
// It is deliberately NOT a filter: BuildTaskTree returns every task the caller
// can see, orphans included, so a row can never go missing by being in the
// tree view instead of the flat one.
func renderListTree(lr *protocol.ListResultBody, w listWanted, out io.Writer) {
	fmt.Fprintln(out, "RUNNERS")
	writeRunnersLimited(lr, out)
	writeServerHostLine(lr, out)
	if len(lr.Runners) == 0 {
		fmt.Fprintln(out, "  "+RunnersEmptyLabel(lr.RunnersWithheld()))
	}
	for _, r := range lr.Runners {
		roots := RunnerRootLabels(r)
		fmt.Fprintf(out, "  %s  host=%s  os=%s  rev=%s  vs-server=%s  tasks=%d/%d  %s  %s  roots=%s  key=%s  binding=%s  serves=%s  link=%s  id=%s  cid=%s%s\n",
			runnerStatusStr(r.Status),
			string(r.Hostname),
			RunnerGOOSStr(r.Goos),
			RunnerRevisionStr(r, 12),
			RunnerBuildRelation(r, lr).Token(),
			len(r.ActiveTasks),
			r.MaxTasks,
			RunnerHostReading(r).Fields(),
			agentProfilesStr(r.AgentProfiles, string(r.AgentBin)),
			strings.Join(roots, ","),
			RunnerKeyStr(r),
			BindingLabel(r.Bound),
			ServesLabel(r.Serves, w.names),
			RunnerLinkStr(r)+runnerLinkTargetSuffix(r)+RunnerLinkRelaySuffix(r),
			r.Id.Hex(),
			RunnerCIDStr(r.Cid),
			"  remote_edit="+RunnerRemoteEditStr(r)+"  file_and_forward_routes="+RunnerDataRoutesStr(r)+"  routes="+RunnerRoutesStr(r)+runnerFileErrorSuffix(r)+maintRowSuffix(r.Maintenance(), false),
		)
	}

	runnerByID := make(map[string]protocol.RunnerInfo, len(lr.Runners))
	for _, r := range lr.Runners {
		runnerByID[r.Id.Hex()] = r
	}
	fmt.Fprintln(out, "TASKS (by creator)")
	writeTaskTree(lr.Tasks, runnerByID, w, out)
	renderListTail(lr, w, out)
}

// writeTaskTree is the rows of `ls --tree`, with and without --parents.
func writeTaskTree(tasks []protocol.TaskInfo, runnerByID map[string]protocol.RunnerInfo, w listWanted, out io.Writer) {
	if len(tasks) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	levels := TaskLevels(tasks)
	for _, row := range BuildTaskTree(tasks) {
		// by= is dropped in this view: the gutter already says who the creator
		// is, and repeating it on every row is the noise the tree replaces.
		// The orphan marker stays, because there the gutter says nothing.
		line := taskLine(row.Task, runnerByID, w.of(&row.Task), levels.Of(&row.Task), w.names)
		if i := strings.Index(line, "  by="); i >= 0 {
			if j := strings.Index(line[i+2:], "  "); j >= 0 {
				line = line[:i] + line[i+2+j:]
			}
		}
		marker := ""
		if row.Orphan {
			marker = " " + orphanMarker
		}
		fmt.Fprintf(out, "  %s%s%s\n", TreePrefix(row.IsLast), line, marker)
	}
}

// orphanMarker flags a task whose creator is not in the listing — pruned, or
// out of scope. Shown rather than silently re-rooted so the reader knows the
// row's position is a fallback, not a fact about who spawned it.
const orphanMarker = "\u2020 orphan"

// runnerJSON is the single source of truth for the JSON shape of a runner row
// in `ls --json`. A struct (not map[string]any) gives deterministic field
// order. Fields mirror the text renderer's columns but as scriptable values:
// agents is the profile list (not the joined "+skills" display string) and
// skills_injected is broken out as its own bool.
type runnerJSON struct {
	Id       string `json:"id"`
	Cid      string `json:"cid"`
	Status   string `json:"status"`
	Hostname string `json:"hostname"`
	GOOS     string `json:"goos"`
	// BuildReported is whether the runner's hello carried its build at all
	// (false: a runner older than the field). BuildRevision is the full
	// commit, "" for a runner built without VCS stamping; BuildDirty is
	// whether that tree had modified tracked files. Always present.
	BuildReported bool   `json:"build_reported"`
	BuildRevision string `json:"build_revision"`
	BuildDirty    bool   `json:"build_dirty"`
	// BuildOrder is the build's place in the history; null when the runner
	// reported none (older than the field, or not stamped with it).
	// BuildVsServer is the build against the server's (the Build* constants:
	// same / older / newer / diverged / differs / unknown), and
	// BuildVsServerCommits by how many commits for older and newer, 0
	// otherwise. Always present.
	BuildOrder           *buildOrderJSON `json:"build_order"`
	BuildVsServer        string          `json:"build_vs_server"`
	BuildVsServerCommits uint32          `json:"build_vs_server_commits"`
	// HostStats is the runner's machine (HostReading.JSON); null when it has
	// reported none.
	HostStats      *HostStatsJSON `json:"host_stats"`
	ActiveTasks    int            `json:"active_tasks"`
	MaxTasks       uint16         `json:"max_tasks"`
	Agents         []string       `json:"agents"`
	SkillsInjected bool           `json:"skills_injected"`
	Roots          []string       `json:"roots"`
	// RootsFileError is why the runner's last reread of its roots file
	// failed; omitted when it read well (roots-reload spec R4).
	RootsFileError string `json:"roots_file_error,omitempty"`
	// AgentsFileError is the same for its agents file: agents then lists the
	// ones still in use.
	AgentsFileError string `json:"agents_file_error,omitempty"`
	// RootModes is each root's worktree mode and skill injection, omitted
	// for a runner that declared none (roots-file spec).
	RootModes []rootModeJSON `json:"root_modes,omitempty"`
	// RemoteEdit is whether the runner takes edits of its roots file from a
	// client: "on", "off", or "unsupported" for a build from before them.
	// Always present.
	RemoteEdit string `json:"remote_edit"`
	// DataRoutes is which routes the runner takes for file transfers and port
	// forwards: "any", "no-direct", "no-splice", or "unsupported" for a build
	// from before the setting. Terminals, exec and git are not covered. Always
	// present.
	DataRoutes string `json:"file_and_forward_routes"`
	// Routes is which routes of --route reach the runner from where this was
	// asked, and the last outcome of direct. Always present.
	Routes runnerRoutesJSON `json:"routes"`
	// Key is the enrolled key's hex; KeyLabel is that key's label in the
	// enrollment store.
	Key      string `json:"key"`
	KeyLabel string `json:"key_label"`
	// Maintenance is what this runner's machine offers, the runner that
	// offers it and each operation's last record (maintenance operations);
	// null when the row carries none. Always present.
	Maintenance *maintJSON `json:"maintenance"`
	// Link is how the runner is connected (dialed_in / dialed_out /
	// dial_record / via); LinkRecord the dial record's 8-hex id and LinkVia
	// the relay runner's identity, "" when the link has none.
	Link       string `json:"link"`
	LinkRecord string `json:"link_record"`
	LinkVia    string `json:"link_via"`
	// LinkTarget is the dial-record candidate the runner answered on, ""
	// for any other link. Always present.
	LinkTarget string `json:"link_target"`
	// BoundTasks is the binding of the key the runner authenticated with
	// (bound enrollment, C2): full ids, [] when unbound.
	BoundTasks []string `json:"bound_tasks"`
	// Serves is whose tasks the runner takes: "operator" and users' names (an
	// id8 for a user the listing has no row of). [] is nobody.
	Serves []string `json:"serves"`
}

// RunnerKeyStr is what a runner row shows for the key it authenticated with:
// the key's label, or its first 16 hex when it has none. Never empty, so the
// column always reads.
func RunnerKeyStr(r protocol.RunnerInfo) string {
	if len(r.KeyLabel) > 0 {
		return string(r.KeyLabel)
	}
	return KeyPrefix16(r.Key[:])
}

// RunnerCIDStr renders RunnerInfo.cid — WHERE a runner is reached right now.
//
// It is its own column because id= stopped answering it: a RunnerID used to BE
// the connection id, so one value showed both at once. An absent cid renders
// "-" rather than the malformed string a zero ConnID stringifies to.
//
// Exported because the TUI's detail popup needs the same rendering; a second
// copy there is how the two surfaces would drift.
func RunnerCIDStr(cid protocol.ConnID) string {
	if cid.TransportLen == 0 {
		return "-"
	}
	return cid.ToObjproto().String()
}

// RunnerGOOSStr words RunnerInfo.goos for a row.
//
// A runner that predates the field reports nothing, and "unknown" is the honest
// rendering: blank would read as "this row does not report the OS", which is
// the ambiguity every other field here was fixed to avoid. Printed always —
// there is no runner without a platform.
// RunnerRevisionStr is a runner row's rev= value: the first hexLen hex of the
// commit its process was built from (ls rows: 12, the width land.py prints;
// the TUI's Rev column: 8), "+dirty" when
// that tree had modified tracked files. Never elided: "unstamped" is a runner
// built without VCS stamping, and "unreported" one whose hello predates the
// field -- which is itself older than every build that reports one.
func RunnerRevisionStr(r protocol.RunnerInfo, hexLen int) string {
	return buildRevisionStr(r.BuildReported(), r.Build(), hexLen)
}

// RunnerRevisionDetail is the long form for a detail view: the full commit,
// with what an unknown or dirty value means.
func RunnerRevisionDetail(r protocol.RunnerInfo) string {
	return buildRevisionDetail(r.BuildReported(), r.Build(), "runner")
}

// ServerRevisionStr is the server line's rev=, in a runner row's form: the
// listing's server_build, "unreported" from a server older than the field.
func ServerRevisionStr(lr *protocol.ListResultBody, hexLen int) string {
	return buildRevisionStr(lr.ServerBuildPresent(), lr.ServerBuild(), hexLen)
}

// ServerRevisionDetail is the server's build in RunnerRevisionDetail's form.
func ServerRevisionDetail(lr *protocol.ListResultBody) string {
	return buildRevisionDetail(lr.ServerBuildPresent(), lr.ServerBuild(), "server")
}

func buildRevisionStr(reported bool, b *protocol.RunnerBuild, hexLen int) string {
	if !reported || b == nil {
		return "unreported"
	}
	rev := string(b.Revision)
	if rev == "" {
		return "unstamped"
	}
	if len(rev) > hexLen {
		rev = rev[:hexLen]
	}
	if b.Dirty() {
		rev += "+dirty"
	}
	return rev
}

func buildRevisionDetail(reported bool, b *protocol.RunnerBuild, who string) string {
	if !reported || b == nil {
		return "unreported (the " + who + " predates reporting its build: older than any build that does)"
	}
	rev := string(b.Revision)
	if rev == "" {
		return "unknown (" + who + " built without VCS stamping)"
	}
	if b.Dirty() {
		return rev + " DIRTY (the revision does not describe this binary)"
	}
	return rev
}

func runnerBuildRevision(r protocol.RunnerInfo) string {
	if b := r.Build(); b != nil {
		return string(b.Revision)
	}
	return ""
}

func runnerBuildDirty(r protocol.RunnerInfo) bool {
	if b := r.Build(); b != nil {
		return b.Dirty()
	}
	return false
}

func RunnerGOOSStr(goos []byte) string {
	if len(goos) == 0 {
		return "unknown"
	}
	return string(goos)
}

// callerKindJSON is who a caller is for a JSON row, "-" when not recorded; its
// program is a key of its own beside it.
func callerKindJSON(c protocol.Caller) string {
	if w := c.Kind.Word(); w != "" {
		return w
	}
	return "-"
}

// taskJSON is the JSON shape of a task row in `ls --json`. Fields mirror the
// text renderer, plus the raw wire timestamps/idle counters (created_at,
// started_at, ended_at, last_output_at, output_idle_ms) that scripts want but
// the compact text line omits. Presence-gated text columns (agent, resumed_by,
// activity, created_by, error) are omitempty so a JSON row stays as small as
// its text counterpart when they don't apply.
type taskJSON struct {
	Id     string `json:"id"`
	Status string `json:"status"`
	Kind   string `json:"kind"`
	Repo   string `json:"repo"`
	// From is who submitted it (operator, agent, credential, schedule, issue;
	// "-" when not recorded), FromSurface through which program (cli, tui,
	// webui; "" when it has none or it was not recorded). The text row's from=
	// is the two in one.
	From        string `json:"from"`
	FromSurface string `json:"from_surface"`
	Agent       string `json:"agent,omitempty"`
	// AssignedTo is the IDENTITY of the runner process this task ran on, "-"
	// when it has not been assigned. The TUI's detail popup has printed it as
	// "assigned to:" all along, so this is the scriptable form of a value the
	// operator surfaces already treat as theirs -- and since identity stopped
	// being the runner's cid, it is the ONLY thing that joins a task row to a
	// runner row (`ls --json` runners carry `id`, and conns carry
	// `principal_runner`). Not omitempty: taskIDStr already words absence as
	// "-", and an absent key would read as "not reported" (item 31).
	AssignedTo string `json:"assigned_to"`
	// SkillsInjected is the display marker's scriptable form: the agent field
	// stays the bare profile name (no "+skills" suffix to re-parse), exactly
	// as runnerJSON splits Agents from SkillsInjected. Not omitempty — false
	// is a real answer here, and an absent key would read as "unknown".
	SkillsInjected bool   `json:"skills_injected"`
	ResumedBy      string `json:"resumed_by,omitempty"`
	// ResumedBySurface is to resumed_by what from_surface is to from.
	ResumedBySurface string `json:"resumed_by_surface,omitempty"`
	// ScheduleID is the schedule the task is bound to (32 hex), absent while
	// it is bound to none: the binding is what is absent, not a zero value.
	ScheduleID string `json:"schedule_id,omitempty"`
	// IssueID is the issue whose decision started the task (32 hex), absent
	// while no issue did.
	IssueID string `json:"issue_id,omitempty"`
	// Name is the task's display name (D21), absent while it has none.
	// CredentialExpiresAt and CredentialLastUsedAt are present on a credential
	// task only (RFC3339; last use is `unknown` until the server sees the
	// credential after it started — the field is never dropped for being
	// unknown).
	Name                 string `json:"name,omitempty"`
	CredentialExpiresAt  string `json:"credential_expires_at,omitempty"`
	CredentialLastUsedAt string `json:"credential_last_used_at,omitempty"`
	Activity             string `json:"activity,omitempty"`
	// Observers on the live session. NOT omitempty: 0 is a real answer ("a
	// session nobody is watching") and an absent key would read as "not
	// reported". Both are 0 for a task with no live session at all — `status`
	// is what separates the two.
	Viewers   uint16 `json:"viewers"`
	Cowriters uint16 `json:"cowriters"`
	ExecCount uint16 `json:"exec_count"`
	// ExecRunPlace is where an exec through exec_run runs for this task
	// (TaskExecRunPlace): "sandbox", "host", "refused" or "unknown"; "" for a
	// task that has started no run. Always present.
	ExecRunPlace string `json:"exec_run_place"`
	// Usage is the tokens the task used. Always present: usage.status says
	// whether there are numbers (TaskUsageJSON).
	Usage TaskUsageJSON `json:"usage"`
	// HeldUntil is when a HELD task's runner stops keeping its child alive,
	// RFC3339 on the clock of the server that arranged the hold. Empty for
	// every task that is not held — absence here is not an elided zero, it is
	// "this task has no hold to describe", the same rule the observer counts
	// follow from the other side.
	HeldUntil string `json:"held_until,omitempty"`
	Caps      string `json:"caps"`
	Scope     string `json:"scope"`
	// ScopeByCap is the FULLY RESOLVED capability -> scope map: every bit the
	// task holds, with the scope that actually applies after the override
	// merge. Emitted always, overrides or not, so a machine reader never has
	// to redo the merge to learn what a verb may target.
	ScopeByCap map[string]string `json:"scope_by_cap"`
	// ConditionsByCap is the grant condition on each held bit that has one,
	// in --grant-condition's spelling; a bit with no entry is unconditioned.
	// Per bit like scope_by_cap, so a forward_local condition cannot read as
	// covering forward_remote. Emitted always, empty included.
	ConditionsByCap map[string]string `json:"conditions_by_cap"`
	// ActionOverlap is the server's action_overlap as bit names, [] when none.
	ActionOverlap []string `json:"action_overlap"`
	// AgentsUnbound is AgentsUnbound's bits, [] when none.
	AgentsUnbound []string `json:"agents_unbound"`
	// The delegation bound, in the forms caps and scope use.
	DelegateCaps  string `json:"delegate_caps"`
	DelegateScope string `json:"delegate_scope"`
	// The spawn limits: the number, or null for unbounded (0 is a limit).
	SpawnDepth     *uint32 `json:"spawn_depth"`
	MaxDescendants *uint32 `json:"max_descendants"`
	Descendants    uint32  `json:"descendants"`
	// Level is the task's generation below a root, counted by the lister from
	// the task set it holds (TaskLevel; not spawn-depth). A number, as
	// descendants is; LevelLowerBound is true when the chain left the set
	// at a creator the viewer cannot see, so the number is a floor (`ls`
	// prints that as "N+"). Both are absent (not 0) where no set was in hand.
	Level           *uint32 `json:"level,omitempty"`
	LevelLowerBound *bool   `json:"level_lower_bound,omitempty"`
	CreatedBy       string  `json:"created_by,omitempty"`
	// Owner is the user the task belongs to, by id and name; both "" for the
	// operator's. IsUser: this row is the user.
	OwnerID string `json:"owner_id"`
	Owner   string `json:"owner"`
	IsUser  bool   `json:"is_user"`
	Prompt  string `json:"prompt"`
	// ExtraArgs is the current run's per-task agent args, [] when none: what a
	// front-end resumes with (specs/2026-11-29-resume-agent-args-design.md).
	ExtraArgs    []string `json:"extra_args"`
	ExitCode     int32    `json:"exit_code"`
	ErrorMessage string   `json:"error_message,omitempty"`
	CreatedAt    uint64   `json:"created_at"`
	StartedAt    uint64   `json:"started_at"`
	EndedAt      uint64   `json:"ended_at"`
	LastOutputAt uint64   `json:"last_output_at"`
	OutputIdleMs uint64   `json:"output_idle_ms"`
	// The self-reported progress line and its server stamp / age, and the
	// live window title. All present at zero: progress_at == 0 is "never
	// written", live_terminal false is "no title to report".
	Progress      string `json:"progress"`
	ProgressAt    uint64 `json:"progress_at"`
	ProgressAgeMs uint64 `json:"progress_age_ms"`
	LiveTerminal  bool   `json:"live_terminal"`
	Title         string `json:"title"`
	// The hook-reported lifecycle (wire word, "" when never reported) with its
	// server stamp / age, and the program's OSC 7501 report (wire words, ""
	// when none; live-only like the title). All present at zero.
	Lifecycle      string `json:"lifecycle"`
	LifecycleAt    uint64 `json:"lifecycle_at"`
	LifecycleAgeMs uint64 `json:"lifecycle_age_ms"`
	ProgramState   string `json:"program_state"`
	ProgramKind    string `json:"program_kind"`
	ProgramMsg     string `json:"program_msg"`
	// Who last wrote the task's authority (TaskInfo's authority_* fields).
	// All present at zero: authority_at == 0 is "recorded before provenance".
	AuthoritySource      string `json:"authority_source"`
	AuthorityActor       string `json:"authority_actor"`
	AuthorityActorHidden bool   `json:"authority_actor_hidden"`
	AuthorityAt          uint64 `json:"authority_at"`
	AuthorityAgeMs       uint64 `json:"authority_age_ms"`
	// Who last moved the parent link (set_parent), apart from the authority
	// record: parent_changed_at == 0 is "never moved".
	ParentChangedBy       string `json:"parent_changed_by"`
	ParentChangedByHidden bool   `json:"parent_changed_by_hidden"`
	ParentChangedAt       uint64 `json:"parent_changed_at"`
	ParentChangedAgeMs    uint64 `json:"parent_changed_age_ms"`
	// Run mode (pillar A, A-D11, A-D14), wire words, all present at zero:
	// end_reason "none" on a live task, deadline 0 when there is none,
	// wait_reason "none" unless a queued background task waits.
	RunMode             string `json:"run_mode"`
	EndReason           string `json:"end_reason"`
	CancelledBy         string `json:"cancelled_by"`
	CancelledByHidden   bool   `json:"cancelled_by_hidden"`
	DeadlineNs          uint64 `json:"deadline_ns"`
	DeadlineRemainingMs uint64 `json:"deadline_remaining_ms"`
	QueueDeadlineNs     uint64 `json:"queue_deadline_ns"`
	WaitReason          string `json:"wait_reason"`
	// wait_runner is the runner a lacks_root wait names, by the task's
	// selector (protocol.RunnerSelector.Target); "" for every other reason.
	WaitRunner string `json:"wait_runner"`
	// The current run's number (A-D20) and whether its session is being
	// recorded now (A-D22).
	Run       uint32 `json:"run"`
	Recording bool   `json:"recording"`
	// Whether the current run is a `session new --oneshot` (A3, A-D29); kind
	// stays "interactive" for one.
	Oneshot bool `json:"oneshot"`
	// The task's group under `ls --json --order MODE` ("" for the unlabelled
	// modes); absent without --order.
	Group *string `json:"group,omitempty"`
	// Whether the current run's child has a PTY (A-D33), on every row:
	// TaskHasPTY.
	Pty bool `json:"pty"`
	// The task's pending caps-request bits: [] when none is pending; absent
	// when the list was not read (listJSON.CapsRequestsErr says why) and on
	// `session ls`, which does not read it.
	Wanted *[]string `json:"wanted,omitempty"`
	// The current (or last) run's background conditions, as stored on the
	// task (A-D7): what a front-end prefills a resume from (A-D15).
	Conditions conditionsJSON `json:"conditions"`
}

// conditionsJSON is BackgroundConditions in wire words; all present at zero.
type conditionsJSON struct {
	DeadlineMs     uint64 `json:"deadline_ms"`
	TurnEnd        string `json:"turn_end"`
	QuietMs        uint64 `json:"quiet_ms"`
	BlockedMs      uint64 `json:"blocked_ms"`
	QueueTimeoutMs uint64 `json:"queue_timeout_ms"`
}

// listJSON is the top-level `ls --json` document.
type listJSON struct {
	Runners []runnerJSON `json:"runners"`
	Tasks   []taskJSON   `json:"tasks"`
	// FinishedOmitted is ListResultBody.finished_omitted: finished tasks the
	// caller may see that the bound left out. Always present, 0 included.
	FinishedOmitted uint32 `json:"finished_omitted"`
	// RunnersWithheld is ListResultBody.runners_withheld: runners is empty
	// because the caller lacks runner_view. Always present, false included.
	RunnersWithheld bool `json:"runners_withheld"`
	// RunnersLimited is ListResultBody.runners_limited: runners holds only the
	// ones the caller's runner_view names. Always present, false included.
	RunnersLimited bool `json:"runners_limited"`
	// ServerHostStats is the server's own machine, carried with the runners;
	// null when the listing has none (see writeServerHostLine).
	ServerHostStats *HostStatsJSON `json:"server_host_stats"`
	// ServerMaintenance is the server's own maintenance operations and their
	// records, under the same gate; null when the listing has none.
	ServerMaintenance *maintJSON `json:"server_maintenance"`
	// ServerBuild is the server process's build; null when the listing has
	// none (as server_host_stats).
	ServerBuild *serverBuildJSON `json:"server_build"`
	// CapsRequestsErr is why every row's wanted is null; absent when the
	// caps-request list was read.
	CapsRequestsErr string `json:"caps_requests_err,omitempty"`
}

// renderListJSON writes a ListResult as a single JSON object to out. Shares the
// same field derivations (agent profiles, caps label, activity, creator id) as
// renderList so the two views can never disagree. Extracted (like renderList)
// so tests can drive it without a live server.
func renderListJSON(lr *protocol.ListResultBody, w listWanted, out io.Writer) {
	renderListJSONGroups(lr, w, out, nil)
}

// renderListJSONGroups is renderListJSON with groups[i] set as task i's group
// (nil: no group key on any row).
func renderListJSONGroups(lr *protocol.ListResultBody, w listWanted, out io.Writer, groups []string) {
	// Non-nil zero-length slices so empty sections encode as [] not null.
	doc := listJSON{Runners: []runnerJSON{}, Tasks: []taskJSON{}, FinishedOmitted: lr.FinishedOmitted, RunnersWithheld: lr.RunnersWithheld(), RunnersLimited: lr.RunnersLimited(), ServerHostStats: ServerHostReading(lr).JSON(),
		ServerMaintenance: maintenanceJSON(lr.ServerMaintenance(), true), ServerBuild: serverBuildOf(lr)}
	if w.err != nil {
		doc.CapsRequestsErr = w.err.Error()
	}

	runnerByID := make(map[string]protocol.RunnerInfo, len(lr.Runners))
	for _, r := range lr.Runners {
		runnerByID[r.Id.Hex()] = r
		roots := make([]string, len(r.AllowedRoots))
		for i, ar := range r.AllowedRoots {
			roots[i] = string(ar.Path)
		}
		doc.Runners = append(doc.Runners, runnerJSON{
			Id:                   r.Id.Hex(),
			Cid:                  RunnerCIDStr(r.Cid),
			Status:               runnerStatusJSON(r.Status),
			Hostname:             string(r.Hostname),
			GOOS:                 RunnerGOOSStr(r.Goos),
			BuildReported:        r.BuildReported(),
			BuildRevision:        runnerBuildRevision(r),
			BuildDirty:           runnerBuildDirty(r),
			BuildOrder:           buildOrderOf(RunnerBuildIn(r, lr)),
			BuildVsServer:        RunnerBuildRelation(r, lr).Kind,
			BuildVsServerCommits: RunnerBuildRelation(r, lr).Commits,
			HostStats:            RunnerHostReading(r).JSON(),
			ActiveTasks:          len(r.ActiveTasks),
			MaxTasks:             r.MaxTasks,
			Agents:               agentProfileNames(r.AgentProfiles, string(r.AgentBin)),
			SkillsInjected:       r.SkillsInjected(),
			Roots:                roots,
			RootModes:            rootModesJSON(r),
			RootsFileError:       runnerRootsFileError(r),
			AgentsFileError:      RunnerAgentsFileError(r),
			RemoteEdit:           RunnerRemoteEditStr(r),
			DataRoutes:           RunnerDataRoutesStr(r),
			Routes:               routesJSON(r),
			Key:                  hex.EncodeToString(r.Key[:]),
			KeyLabel:             string(r.KeyLabel),
			Maintenance:          maintenanceJSON(r.Maintenance(), false),
			Link:                 r.Link.String(),
			LinkRecord:           runnerLinkRecordJSON(r),
			LinkVia:              RunnerLinkViaHex(r),
			LinkTarget:           string(r.LinkTarget),
			BoundTasks:           boundTasksJSON(r.Bound),
			Serves:               ServesList(r.Serves, w.names),
		})
	}

	levels := TaskLevels(lr.Tasks)
	for i := range lr.Tasks {
		tj := newTaskJSON(&lr.Tasks[i], runnerByID)
		tj.setLevel(levels.Of(&lr.Tasks[i]))
		if tj.OwnerID != "" {
			tj.Owner = w.names.Label(lr.Tasks[i].Owner)
		}
		if groups != nil {
			tj.Group = &groups[i]
		}
		if w.err == nil {
			names := CapsBitNames(w.of(&lr.Tasks[i]))
			tj.Wanted = &names
		}
		doc.Tasks = append(doc.Tasks, tj)
	}

	enc := json.NewEncoder(out)
	_ = enc.Encode(doc)
}

// newTaskJSON builds the shared per-task JSON view. Single source of truth for
// the task vocabulary of BOTH `ls --json` and `session ls`, so the overlapping
// fields can never drift in name, casing, or derivation. runnerByID resolves
// the task's runner for the agent-bin fallback (a task with no own profile
// shows its runner's default bin); pass nil to skip that fallback.
func newTaskJSON(t *protocol.TaskInfo, runnerByID map[string]protocol.RunnerInfo) taskJSON {
	// agent: prefer the task's own resolved profile, else its runner's default
	// bin — the same precedence renderList uses for the text column.
	agent := string(t.AgentProfile)
	skills := t.SkillsInjected()
	if agent == "" && runnerByID != nil {
		if r, ok := runnerByID[t.AssignedTo.Hex()]; ok {
			agent = string(r.AgentBin)
			skills = r.SkillsInjected()
		}
	}
	activity := ""
	if t.LastOutputAt > 0 {
		activity = ActivityStr(t.OutputIdleMs)
	}
	scheduleID := TaskScheduleHex(t)
	var credExpires, credLastUsed string
	if t.Kind == protocol.TaskKind_Credential {
		credExpires, credLastUsed = CredentialExpiryLabel(t), CredentialLastUsedLabel(t)
	}
	return taskJSON{
		ScheduleID:           scheduleID,
		IssueID:              TaskIssueHex(t),
		Name:                 string(t.Name),
		CredentialExpiresAt:  credExpires,
		CredentialLastUsedAt: credLastUsed,
		Id:                   taskIDHexOrEmpty(t.Id.Id[:]),
		Status:               taskStatusJSON(t.Status),
		Kind:                 taskKindJSON(t.Kind),
		Repo:                 string(t.RepoPath),
		From:                 callerKindJSON(t.Origin),
		FromSurface:          t.Origin.Surface.Word(),
		Agent:                agent,
		AssignedTo:           taskIDStr(t.AssignedTo.Id[:]),
		SkillsInjected:       skills,
		ResumedBy:            t.ResumedBy.Kind.Word(),
		ResumedBySurface:     t.ResumedBy.Surface.Word(),
		Activity:             activity,
		Viewers:              t.Viewers,
		Cowriters:            t.Cowriters,
		ExecCount:            t.ExecCount,
		ExecRunPlace:         TaskExecRunPlace(t),
		Usage:                taskUsageJSON(t.Usage),
		HeldUntil:            heldUntilStr(t.HoldDeadlineNs),
		Caps:                 CapsLabel(t.Capabilities),
		Scope:                ScopeLabel(t.Scope),
		ScopeByCap:           ResolvedScopeByCap(t.Capabilities, t.Scope, t.Overrides),
		ConditionsByCap:      ConditionsByCap(t.Capabilities, t.Overrides, t.GrantConditions),
		ActionOverlap:        ActionOverlapNames(t.ActionOverlap),
		AgentsUnbound:        AgentsUnboundNames(AgentsUnbound(t.Capabilities, t.Scope, t.Overrides)),
		DelegateCaps:         CapsLabel(t.DelegateCaps),
		DelegateScope:        ScopeLabel(t.DelegateScope),
		SpawnDepth:           LimitJSON(t.SpawnDepth),
		MaxDescendants:       LimitJSON(t.MaxDescendants),
		Descendants:          t.Descendants,
		CreatedBy:            taskIDHexOrEmpty(t.CreatorTaskId.Id[:]),
		OwnerID:              taskIDHexOrEmpty(t.Owner.Id[:]),
		IsUser:               t.IsUser(),
		Prompt:               string(t.Prompt),
		ExtraArgs:            nonNilArgs(t.ExtraArgs.AsStrings()),
		ExitCode:             t.ExitCode,
		ErrorMessage:         string(t.ErrorMessage),
		CreatedAt:            t.CreatedAt,
		StartedAt:            t.StartedAt,
		EndedAt:              t.EndedAt,
		LastOutputAt:         t.LastOutputAt,
		OutputIdleMs:         t.OutputIdleMs,
		Progress:             string(t.Progress),
		ProgressAt:           t.ProgressAt,
		ProgressAgeMs:        t.ProgressAgeMs,
		LiveTerminal:         t.LiveTerminal(),
		Title:                string(t.Title),
		Lifecycle:            protocol.LifecycleWord(t.Lifecycle),
		LifecycleAt:          t.LifecycleAt,
		LifecycleAgeMs:       t.LifecycleAgeMs,
		ProgramState:         protocol.ProgramWord(t.ProgramState),
		ProgramKind:          protocol.ProgramKindWord(t.ProgramKind),
		ProgramMsg:           string(t.ProgramMsg),

		AuthoritySource:      t.AuthoritySource.String(),
		AuthorityActor:       taskIDHexOrEmpty(t.AuthorityActor.Id[:]),
		AuthorityActorHidden: t.AuthorityActorHidden(),
		AuthorityAt:          t.AuthorityAt,
		AuthorityAgeMs:       t.AuthorityAgeMs,

		ParentChangedBy:       taskIDHexOrEmpty(t.ParentChangedBy.Id[:]),
		ParentChangedByHidden: t.ParentChangedByHidden(),
		ParentChangedAt:       t.ParentChangedAt,
		ParentChangedAgeMs:    t.ParentChangedAgeMs,

		RunMode:             EnumWireName(t.RunMode.String()),
		EndReason:           EnumWireName(t.EndReason.String()),
		CancelledBy:         taskIDHexOrEmpty(t.CancelledBy.Id[:]),
		CancelledByHidden:   t.CancelledByHidden(),
		DeadlineNs:          t.DeadlineNs,
		DeadlineRemainingMs: t.DeadlineRemainingMs,
		QueueDeadlineNs:     t.QueueDeadlineNs,
		WaitReason:          EnumWireName(t.WaitReason.String()),
		WaitRunner:          waitRunner(t),
		Run:                 t.Run,
		Recording:           t.Recording(),
		Oneshot:             t.Kind == protocol.TaskKind_Oneshot,
		Pty:                 TaskHasPTY(t),
		Conditions: conditionsJSON{
			DeadlineMs: t.Conditions.DeadlineMs, TurnEnd: EnumWireName(t.Conditions.TurnEnd.String()),
			QuietMs: t.Conditions.QuietMs, BlockedMs: t.Conditions.BlockedMs, QueueTimeoutMs: t.Conditions.QueueTimeoutMs,
		},
	}
}

// sessionJSON is one `session ls` row: the shared taskJSON view (embedded, so
// its fields promote to top level and stay byte-identical to `ls --json`) plus
// the two session-only fields no other view carries — attach state and replay
// ring size. After this, `session ls` differs from `ls --json` ONLY by the
// interactive filter and these two extra fields.
type sessionJSON struct {
	taskJSON
	IsAttached      bool   `json:"is_attached"`
	RingBufferBytes uint64 `json:"ring_buffer_bytes"`
}

// renderSessionsJSON writes one JSON object per line (JSON Lines) for each
// interactive session in lr. Extracted (like renderListJSON) so tests drive it
// without a live server. JSON Lines — not a single object — because a session
// list is commonly piped one-per-line (xargs/while-read) to attach/kill.
func renderSessionsJSON(lr *protocol.ListResultBody, out io.Writer) {
	runnerByID := make(map[string]protocol.RunnerInfo, len(lr.Runners))
	for _, r := range lr.Runners {
		runnerByID[r.Id.Hex()] = r
	}
	enc := json.NewEncoder(out)
	levels := TaskLevels(lr.Tasks)
	for i := range lr.Tasks {
		t := &lr.Tasks[i]
		if !protocol.IsSessionKind(t.Kind) {
			continue
		}
		tj := newTaskJSON(t, runnerByID)
		tj.setLevel(levels.Of(t))
		_ = enc.Encode(sessionJSON{
			taskJSON:        tj,
			IsAttached:      t.IsAttached(),
			RingBufferBytes: t.RingBufferBytes,
		})
	}
}

// setLevel fills the level fields; a nil level leaves both absent.
func (j *taskJSON) setLevel(l *TaskLevel) {
	if l == nil {
		return
	}
	n, lb := uint32(l.N), l.AtLeast
	j.Level, j.LevelLowerBound = &n, &lb
}

// taskIDHexOrEmpty returns the full hex encoding of a task id, or "" when every
// byte is zero. The JSON counterpart of taskIDStr's "-" sentinel: an empty
// string is the natural "absent" value for a scripting consumer (matches the
// whoami --json convention).
func taskIDHexOrEmpty(b []byte) string {
	if s := taskIDStr(b); s != "-" {
		return s
	}
	return ""
}

// runnerStatusJSON renders RunnerStatus as a lowercase scripting token, the
// trimmed counterpart of the fixed-width runnerStatusStr.
func runnerStatusJSON(s protocol.RunnerStatus) string {
	switch s {
	case protocol.RunnerStatus_Idle:
		return "idle"
	case protocol.RunnerStatus_Busy:
		return "busy"
	case protocol.RunnerStatus_Draining:
		return "draining"
	default:
		return "offline"
	}
}

// heldUntilStr renders a hold deadline for a machine reader, or "" when the
// task has no hold. RFC3339 rather than raw nanos: every other timestamp this
// output carries is formatted, and a scripting caller comparing "how long
// left" wants a date it can parse with the same tool as the rest.
func heldUntilStr(ns uint64) string {
	if ns == 0 {
		return ""
	}
	return time.Unix(0, int64(ns)).Format(time.RFC3339)
}

// taskStatusJSON renders TaskStatus as a lowercase scripting token, the trimmed
// counterpart of the fixed-width taskStatusStr.
func taskStatusJSON(s protocol.TaskStatus) string {
	return strings.ToLower(strings.TrimSpace(taskStatusStr(s)))
}

// taskKindJSON renders TaskKind as a lowercase scripting token (oneshot /
// interactive / "?"), the trimmed counterpart of taskKindStr.
func taskKindJSON(k protocol.TaskKind) string {
	return strings.TrimSpace(taskKindStr(k))
}

// KindLabel is a task's kind word with its current run's marks: a
// `session new --oneshot` run is kind interactive (A-D29) and reads
// "interactive+oneshot". One token, as agent= carries "+skills", so the `ls`
// row's columns stay whitespace-separated. An ordinary session carries no
// mark. Shared by the `ls` row, the TUI detail popup and the WebUI row.
//
// The PTY (A-D33) is marked only where the run's choice is not its mode's
// default: "+pipe" on an interactive run without a PTY, "+pty" on a one-shot
// with one — "interactive+pipe", "interactive+oneshot+pty". The default rows
// read as before, and every mark names a choice someone made; `ls --json`'s
// `pty` states it on every row.
func KindLabel(t *protocol.TaskInfo) string {
	if t.IsUser() {
		return "user"
	}
	return taskKindJSON(t.Kind) + RunMark(t)
}

// RunMark is KindLabel's marks alone, for a surface that words the kind
// itself (the TUI detail popup). Only a non-default PTY choice is marked:
// "+pipe" on an interactive run without a PTY, "+pty" on a oneshot run with
// one.
func RunMark(t *protocol.TaskInfo) string {
	switch t.Kind {
	case protocol.TaskKind_Oneshot:
		if !t.NoPty() {
			return "+pty"
		}
	case protocol.TaskKind_Interactive:
		if t.NoPty() {
			return "+pipe"
		}
	}
	return ""
}

// TaskHasPTY reports whether the task's current run gives its child a PTY
// (A-D33): an interactive or oneshot run unless it went without one. A stream
// session never has one.
func TaskHasPTY(t *protocol.TaskInfo) bool {
	return protocol.IsPTYKind(t.Kind) && !t.NoPty()
}

// agentProfileNames returns a runner's advertised agent profile names, falling
// back to [bin] when the runner advertised none (legacy). Empty bin yields an
// empty slice. Shared derivation behind agentProfilesStr's display string and
// runnerJSON.Agents so the text and JSON views agree.
func agentProfileNames(profiles []protocol.AgentProfileName, bin string) []string {
	if len(profiles) == 0 {
		if bin == "" {
			return []string{}
		}
		return []string{bin}
	}
	names := make([]string, len(profiles))
	for i, p := range profiles {
		names[i] = string(p.Name)
	}
	return names
}

// agentStr renders a peer's agent descriptor for the ls output: the agent
// binary basename, plus "+skills" when the runner injects the harness skill.
// Empty bin renders as "?".
func agentStr(bin string, injected bool) string {
	if bin == "" {
		bin = "?"
	}
	if injected {
		return "agent=" + bin + "+skills"
	}
	return "agent=" + bin
}

// agentProfilesStr renders a runner's agent descriptor extended to its full
// advertised profile set: a multi-profile runner shows "agent=claude,codex"
// instead of just its process-level AgentBin; a legacy runner that advertised
// no AgentProfiles shows its bin. No +skills: whether a task gets the skills
// is its root's setting, marked on each root (RootLabel). Mirrors the TUI's
// agentProfilesDescriptor / WebUI picker so all three UIs agree.
func agentProfilesStr(profiles []protocol.AgentProfileName, bin string) string {
	if len(profiles) == 0 {
		return agentStr(bin, false)
	}
	names := make([]string, len(profiles))
	for i, p := range profiles {
		names[i] = string(p.Name)
	}
	return "agent=" + strings.Join(names, ",")
}

// List (package-level) is a thin wrapper that opens a fresh Client per call.
// Suitable for short-lived CLI processes (harness-cli). Long-lived consumers
// should hold a *Client and call (*Client).List instead.
func List(ctx context.Context, peerCID objproto.ConnectionID, out io.Writer, finished uint32) error {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.List(ctx, out, finished)
}

// ListJSON is the package-level --json wrapper: opens a fresh Client, writes the
// snapshot as one JSON object, and closes. Mirrors List for short-lived CLI use.
// ListTree is a package-level fresh-dial wrapper for (*Client).ListTree.
func ListTree(ctx context.Context, peerCID objproto.ConnectionID, out io.Writer, finished uint32) error {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.ListTree(ctx, out, finished)
}

func ListJSON(ctx context.Context, peerCID objproto.ConnectionID, out io.Writer, finished uint32) error {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.ListJSON(ctx, out, finished)
}

func ListOrdered(ctx context.Context, peerCID objproto.ConnectionID, out io.Writer, o TaskOrder, asJSON bool, finished uint32) error {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.ListOrdered(ctx, out, o, asJSON, finished)
}

// SessionListJSON is the package-level wrapper for `session ls`: opens a fresh
// Client, writes interactive sessions as JSON Lines, and closes.
func SessionListJSON(ctx context.Context, peerCID objproto.ConnectionID, out io.Writer) error {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.SessionListJSON(ctx, out)
}

func runnerStatusStr(s protocol.RunnerStatus) string {
	switch s {
	case protocol.RunnerStatus_Idle:
		return "Idle    "
	case protocol.RunnerStatus_Busy:
		return "Busy    "
	case protocol.RunnerStatus_Draining:
		return "Draining"
	default:
		return "Offline "
	}
}

// taskKindStr renders TaskKind as a fixed-width column. Vocabulary matches
// the TUI detail popup (tui/detail.go taskKindStr): oneshot / interactive.
// An interactive row explains its empty prompt= by itself; a oneshot row
// with an empty prompt really was submitted with one.
func taskKindStr(k protocol.TaskKind) string {
	switch k {
	case protocol.TaskKind_Oneshot:
		return "oneshot    "
	case protocol.TaskKind_Interactive:
		return "interactive"
	case protocol.TaskKind_Stream:
		// Padded to the same width as its neighbours: this column is
		// fixed-width and a short value shifts every field after it.
		return "stream     "
	case protocol.TaskKind_Credential:
		return "credential "
	}
	return "?          "
}

func taskStatusStr(s protocol.TaskStatus) string {
	switch s {
	case protocol.TaskStatus_Queued:
		return "Queued   "
	case protocol.TaskStatus_Running:
		return "Running  "
	case protocol.TaskStatus_Succeeded:
		return "Succeeded"
	case protocol.TaskStatus_Failed:
		return "Failed   "
	case protocol.TaskStatus_Cancelled:
		return "Cancelled"
	case protocol.TaskStatus_Detached:
		return "Detached "
	case protocol.TaskStatus_Held:
		return "Held     "
	case protocol.TaskStatus_Active:
		return "Active   "
	}
	return "?"
}

// taskIDStr returns the full hex encoding of b, or "-" if every byte is zero.
// Full length is required so the printed value can be copy-pasted directly
// into harness-cli subcommands (cancel / logs / file push / file pull / ...).
func taskIDStr(b []byte) string {
	allZero := true
	for _, v := range b {
		if v != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return "-"
	}
	const tab = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, v := range b {
		out = append(out, tab[v>>4], tab[v&0xf])
	}
	return string(out)
}

// LimitJSON is a spawn limit in the machine form: the number, or nil (JSON
// null) for unbounded, since 0 is a real limit.
func LimitJSON(l protocol.SpawnLimit) *uint32 {
	if !l.Limited() {
		return nil
	}
	v := l.Value()
	return &v
}

// TaskScheduleHex is the schedule a task is bound to, as 32 hex, or "" when it
// is bound to none. Gated on the binding existing (checklist 31), never on its
// value; the `schedule=` field of an ls row is its first 8 characters, the
// WebUI's task row and sheet read it from here too.
func TaskScheduleHex(t *protocol.TaskInfo) string {
	if t.SchedulePresent() {
		if id := t.ScheduleId(); id != nil {
			return hex.EncodeToString(id.Id[:])
		}
	}
	return ""
}

// runnerLinkTargetSuffix is the "  target=<url>" a runner row carries after
// link= when a dial record reached it: a named cid= reads as @<hex>, and this
// is the URL it stands for. Empty when the runner has no link target.
func runnerLinkTargetSuffix(r protocol.RunnerInfo) string {
	if len(r.LinkTarget) == 0 {
		return ""
	}
	return "  target=" + string(r.LinkTarget)
}

// nonNilArgs turns an empty arg list into [] so `extra_args` is never null in
// JSON: "no args" is a value, not an absent field.
func nonNilArgs(a []string) []string {
	if a == nil {
		return []string{}
	}
	return a
}

// serverBuildJSON is ls --json's server_build: the full commit ("" built
// without VCS stamping) and whether its tree was dirty.
type serverBuildJSON struct {
	Revision string `json:"revision"`
	Dirty    bool   `json:"dirty"`
	// Order as runnerJSON.BuildOrder: null when the server reported none.
	Order *buildOrderJSON `json:"order"`
}

// buildOrderJSON is a RunnerBuild's order: the commit count, whether the
// commit was on the trunk, and the commit time in unix seconds (0: none).
type buildOrderJSON struct {
	CommitCount uint32 `json:"commit_count"`
	OnTrunk     bool   `json:"on_trunk"`
	CommitTime  uint64 `json:"commit_time"`
}

func buildOrderOf(b Build) *buildOrderJSON {
	o := b.Order
	if o == nil {
		return nil
	}
	return &buildOrderJSON{CommitCount: o.CommitCount, OnTrunk: o.OnTrunk(), CommitTime: o.CommitTime}
}

func serverBuildOf(lr *protocol.ListResultBody) *serverBuildJSON {
	b := lr.ServerBuild()
	if !lr.ServerBuildPresent() || b == nil {
		return nil
	}
	return &serverBuildJSON{Revision: string(b.Revision), Dirty: b.Dirty(), Order: buildOrderOf(ServerBuildIn(lr))}
}

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/harnessdirs"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// LifecycleSet reports the caller's OWN lifecycle state. The request names no
// task: the server writes the connection's principal, so this only works from
// inside a task. reportedAt is the reporter's clock when the hook started; the
// server drops a report older than the last one it accepted (stale).
func (c *Client) LifecycleSet(ctx context.Context, st protocol.LifecycleState, reportedAt int64) (*protocol.LifecycleSetResponse, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_LifecycleSet}}
	req.SetLifecycleSet(protocol.LifecycleSetRequest{Lifecycle: st, ReportedAt: uint64(reportedAt)})
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	out := resp.LifecycleSet()
	if resp.Kind != protocol.TaskControlKind_LifecycleSet || out == nil {
		return nil, fmt.Errorf("unexpected response kind: %v", resp.Kind)
	}
	return out, nil
}

// LifecycleSet (package-level) dials an agent connection for one call — the
// short-lived harness-cli a hook runs.
func LifecycleSet(ctx context.Context, peerCID objproto.ConnectionID, st protocol.LifecycleState, reportedAt int64) (*protocol.LifecycleSetResponse, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.LifecycleSet(ctx, st, reportedAt)
}

// LifecycleShown reports whether t's lifecycle is rendered at all: not for a
// finished task, which must not read "working" (D14). A live task that never
// reported IS rendered, as "-": hooks that do not fire (an agent without them,
// a runner that predates them) must not look like a quiet task (D28). A
// credential task has no process, so no hooks that could report: it has no
// lifecycle to render, rather than one that never reported.
func LifecycleShown(t *protocol.TaskInfo) bool {
	return t.Kind != protocol.TaskKind_Credential && !protocol.FinishedStatus(t.Status)
}

// LifecycleStr is `lifecycle=waiting (3m ago)` for the CLI `ls` row,
// `lifecycle=-` when the task never reported one, "" when it has ended.
func LifecycleStr(t *protocol.TaskInfo) string {
	if !LifecycleShown(t) {
		return ""
	}
	if t.LifecycleAt == 0 {
		return "lifecycle=-"
	}
	return fmt.Sprintf("lifecycle=%s (%s)", protocol.LifecycleWord(t.Lifecycle), AgeStr(t.LifecycleAgeMs))
}

// LifecycleBadge is the list badge: `work:5s`, `wait:3m`, `ready:12m` or
// `err:30s`, and `lc:-` for a live task that never reported. The words differ
// from the wire names so `ready` cannot be confused with the output-activity
// badge's `idle:3m`, which is shown beside it. "" for a finished task.
func LifecycleBadge(t *protocol.TaskInfo) string {
	if !LifecycleShown(t) {
		return ""
	}
	var word string
	switch {
	case t.LifecycleAt == 0:
		return "lc:-"
	case t.Lifecycle == protocol.LifecycleState_Working:
		word = "work"
	case t.Lifecycle == protocol.LifecycleState_Waiting:
		word = "wait"
	case t.Lifecycle == protocol.LifecycleState_Idle:
		word = "ready"
	case t.Lifecycle == protocol.LifecycleState_Error:
		word = "err"
	default:
		return "lc:-"
	}
	return word + ":" + shortAge(t.LifecycleAgeMs)
}

// shortAge is ActivityStr's minute/second form: "3m", "30s".
func shortAge(ageMs uint64) string {
	d := time.Duration(ageMs) * time.Millisecond
	if d >= time.Minute {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	return fmt.Sprintf("%ds", int(d/time.Second))
}

// ProgramStr is `program=blocked:question` for the CLI `ls` row: the
// program's own OSC 7501 report, kind only with blocked, never the msg (a
// free-form line belongs in the detail views). "" when the task has no live
// terminal or its program never reported.
func ProgramStr(t *protocol.TaskInfo) string {
	if !t.LiveTerminal() || t.ProgramState == protocol.ProgramState_None {
		return ""
	}
	s := "program=" + protocol.ProgramWord(t.ProgramState)
	if k := protocol.ProgramKindWord(t.ProgramKind); k != "" {
		s += ":" + k
	}
	return s
}

// ProgramBadge is the list badge for the program's own report: p:<wire word>
// (p:working, p:idle, p:blocked, ...), "" when the task has no live terminal or
// its program never reported (ProgramStr's rule). The TUI shows it where the
// lifecycle badge would be, for an agent with no hooks.
func ProgramBadge(t *protocol.TaskInfo) string {
	if !t.LiveTerminal() || t.ProgramState == protocol.ProgramState_None {
		return ""
	}
	return "p:" + protocol.ProgramWord(t.ProgramState)
}

// ProgramDetail is the detail views' program line: `blocked (question) — q?`,
// each part only when present; "" when the program never reported.
func ProgramDetail(t *protocol.TaskInfo) string {
	if t.ProgramState == protocol.ProgramState_None {
		return ""
	}
	s := protocol.ProgramWord(t.ProgramState)
	if k := protocol.ProgramKindWord(t.ProgramKind); k != "" {
		s += " (" + k + ")"
	}
	if len(t.ProgramMsg) > 0 {
		s += " — " + string(t.ProgramMsg)
	}
	return s
}

// hookEvent is what a hook's stdin says about the event that fired it. Only
// the fields the lifecycle needs are read; the zero value means "no hook
// input" (a hand-run command, or an agent whose hook JSON this does not know),
// and then the argv word is the state.
//
// Claude Code, Codex and Kiro share these hook input fields (kiro-cli 3.8.0
// sends `{session_id, hook_event_name, cwd, ...}` on its hooks' stdin,
// measured 2026-12-02). Runtime selection is explicit in hookEventFor, rather
// than inferred from the payload.
type hookEvent struct {
	Name      string `json:"hook_event_name"`
	AgentID   string `json:"agent_id"`
	Interrupt bool   `json:"is_interrupt"`
}

// hookEventFor reads the hook input for the agent the hook command names
// (`--hook claude`, `--hook codex`, `--hook agy` or `--hook kiro`). Which agent's JSON is never guessed from the
// JSON: a nested agent inherits the env, and one agent can replay another's
// hook config. No --hook (a hand-run command) or no stdin is no input.
// Another agent is added here with its own reading.
func hookEventFor(hook string, stdin io.Reader) hookEvent {
	if stdin == nil {
		return hookEvent{}
	}
	switch hook {
	case "claude", "codex", "kiro":
		return parseHookInput(stdin)
	case "agy":
		return parseAgyHookInput(stdin)
	}
	return hookEvent{}
}

// parseHookInput reads a hook's stdin JSON. PostToolUse carries the tool's
// whole output, so the read is bounded; anything unreadable is "no input".
func parseHookInput(r io.Reader) hookEvent {
	var ev hookEvent
	if err := json.NewDecoder(io.LimitReader(r, 16<<20)).Decode(&ev); err != nil {
		return hookEvent{}
	}
	return ev
}

// parseAgyHookInput reads Antigravity's hook stdin JSON.
func parseAgyHookInput(r io.Reader) hookEvent {
	var payload struct {
		TerminationReason string `json:"terminationReason"`
	}
	if err := json.NewDecoder(io.LimitReader(r, 16<<20)).Decode(&payload); err != nil {
		return hookEvent{}
	}
	var ev hookEvent
	switch {
	case payload.TerminationReason == "ERROR":
		ev.Name = "StopFailure"
	case payload.TerminationReason != "":
		ev.Name = "Stop"
	}
	return ev
}

// hookState is what one task's hooks remember between invocations: the
// subagents still running and whether the parent is inside a turn. It exists
// because claude 2.1.311 ends the parent's turn (Stop) right after launching
// a subagent, which then works on its own and hands back in a new turn
// (measured 2026-10-27): a Stop with live subagents is not idle.
type hookState struct {
	Subagents map[string]bool `json:"subagents,omitempty"`
	InTurn    bool            `json:"in_turn"`
	// LastSent / LastSentAt are the newest report the server ACCEPTED (Ok),
	// so a repeat of it can be skipped. A stale answer records nothing: the
	// server then holds something newer than this report.
	LastSent   string `json:"last_sent,omitempty"`
	LastSentAt int64  `json:"last_sent_at,omitempty"`
}

// next applies one hook event and returns the task's state after it. argv is
// the state the hook's command line names, used as-is for events this table
// does not interpret.
func (st *hookState) next(ev hookEvent, argv protocol.LifecycleState) protocol.LifecycleState {
	if st.Subagents == nil {
		st.Subagents = map[string]bool{}
	}
	idleUnlessSubagents := func() protocol.LifecycleState {
		if len(st.Subagents) > 0 {
			return protocol.LifecycleState_Working
		}
		return protocol.LifecycleState_Idle
	}
	switch ev.Name {
	case "SessionStart":
		// A new process: nothing of the old one's subagents survives.
		st.Subagents, st.InTurn = map[string]bool{}, false
		return protocol.LifecycleState_Idle
	case "UserPromptSubmit":
		st.InTurn = true
		return protocol.LifecycleState_Working
	case "SubagentStart":
		if ev.AgentID != "" {
			st.Subagents[ev.AgentID] = true
		}
		return protocol.LifecycleState_Working
	case "SubagentStop":
		// claude also stops subagents it never announced; forgetting one we
		// do not hold changes nothing.
		delete(st.Subagents, ev.AgentID)
		if st.InTurn {
			return protocol.LifecycleState_Working
		}
		return idleUnlessSubagents()
	case "Stop":
		if ev.AgentID == "" {
			st.InTurn = false
		}
		return idleUnlessSubagents()
	case "StopFailure":
		st.InTurn = false
		return protocol.LifecycleState_Error
	case "Interrupt":
		st.InTurn = false
		return idleUnlessSubagents()
	case "SessionEnd":
		st.Subagents, st.InTurn = map[string]bool{}, false
		return protocol.LifecycleState_Idle
	case "PostToolUse":
		return protocol.LifecycleState_Working
	case "PostToolUseFailure":
		// Esc during a tool ends the parent's turn with no Stop hook; any
		// other failure is a tool that failed inside a turn that goes on.
		if ev.Interrupt && ev.AgentID == "" {
			st.InTurn = false
			return idleUnlessSubagents()
		}
		return protocol.LifecycleState_Working
	case "PermissionRequest", "Elicitation", "PreToolUse":
		// The human must answer, whoever asked (a subagent's prompt too).
		return protocol.LifecycleState_Waiting
	}
	return argv
}

// hookResult is one hook's computed report: the state, the reporter stamp it
// carries, and whether it repeats the last accepted report and can be skipped.
type hookResult struct {
	state      protocol.LifecycleState
	reportedAt int64
	skip       bool
}

func hookStatePath(taskHex string) (string, bool) {
	if taskHex == "" {
		return "", false
	}
	dir, err := harnessdirs.Cache()
	if err != nil {
		return "", false
	}
	return filepath.Join(dir, "lifecycle-"+taskHex+".json"), true
}

// hookLockWait bounds one wait for the other hooks of the task. A hook waits
// twice, before and after it sends.
const hookLockWait = 2 * time.Second

// withHookState runs fn on the task's state under an exclusive lock and saves
// the result. Hooks are async, so several run at once; without the lock two
// of them read the same state and one update is lost. The lock is the kernel's,
// on the state file itself: waiters sleep until it is theirs, and a hook that
// dies releases it. (A lock file polled for with O_EXCL let 156 of 200
// concurrent hooks on Windows run out of time.) The file is written in place,
// not replaced: a replacement would not carry the lock. It is emptied first, so
// a write cut short leaves unreadable JSON, which the next hook reads as no
// state, and not a mix of two states.
//
// Any file error, and a lock not had within hookLockWait, runs fn on a fresh
// state and saves nothing: the report is then still sent, and only subagent
// tracking and the repeat-skip are lost.
func withHookState(taskHex string, fn func(st *hookState)) {
	f := openHookState(taskHex)
	if f == nil {
		fn(&hookState{})
		return
	}
	defer f.Close()
	defer unlockFile(f)
	var st hookState
	if b, err := io.ReadAll(f); err != nil || json.Unmarshal(b, &st) != nil {
		st = hookState{}
	}
	fn(&st)
	if b, err := json.Marshal(&st); err == nil {
		if f.Truncate(0) == nil {
			_, _ = f.WriteAt(b, 0)
		}
	}
}

// openHookState opens the task's state file and locks it, or returns nil.
func openHookState(taskHex string) *os.File {
	path, ok := hookStatePath(taskHex)
	if !ok || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil
	}
	locked := make(chan error, 1)
	go func() { locked <- lockFile(f) }()
	select {
	case err := <-locked:
		if err != nil {
			f.Close()
			return nil
		}
		return f
	case <-time.After(hookLockWait):
		go func() { // the wait cannot be called off: give the lock back when it comes
			if <-locked == nil {
				unlockFile(f)
			}
			f.Close()
		}()
		return nil
	}
}

// applyHookEvent advances the task's state by one event and stamps the report
// INSIDE the lock: the order hooks take the lock is the order their states were
// computed, so stamping there makes the server's stamp order agree with it.
func applyHookEvent(taskHex string, ev hookEvent, argv protocol.LifecycleState) hookResult {
	var r hookResult
	withHookState(taskHex, func(st *hookState) {
		r.state = st.next(ev, argv)
		r.reportedAt = time.Now().UnixNano()
		r.skip = taskHex != "" && st.LastSent == protocol.LifecycleWord(r.state)
		if !r.skip {
			// What the server holds is unknown until recordSent; a hook killed
			// before it, or refused the lock there, must not leave the old
			// record for a later report to be skipped against.
			st.LastSent = ""
		}
	})
	return r
}

// recordSent remembers an accepted report so a repeat of it can be skipped,
// unless a newer accepted one is already recorded. A stale answer clears the
// record: the server holds a newer state than this hook knows.
func recordSent(taskHex string, r hookResult, status protocol.LifecycleSetStatus) {
	withHookState(taskHex, func(st *hookState) {
		switch status {
		case protocol.LifecycleSetStatus_Ok:
			if r.reportedAt > st.LastSentAt {
				st.LastSent, st.LastSentAt = protocol.LifecycleWord(r.state), r.reportedAt
			}
		default:
			st.LastSent, st.LastSentAt = "", 0
		}
	})
}

// ReportLifecycle is the body of `harness-cli lifecycle <state>`. It reads the
// hook's stdin when there is one, folds the event into the task's state (see
// hookState), skips a repeat of the last accepted report, and sends with a
// short timeout. It never fails: it runs inside the agent's hook pipeline, so
// a down server is one line on errw, not an error the agent sees. For agy, it writes
// the required response JSON to outw so the agent pipeline does not block.
func ReportLifecycle(ctx context.Context, cid func() objproto.ConnectionID, word, hook string, stdin io.Reader, outw, errw io.Writer) {
	if hook == "agy" && outw != nil {
		if word == "waiting" {
			defer fmt.Fprintln(outw, `{"decision":"allow"}`)
		} else {
			defer fmt.Fprintln(outw, `{}`)
		}
	}
	argv, ok := protocol.ParseLifecycleState(word)
	if !ok {
		fmt.Fprintf(errw, "lifecycle: unknown state %q\n", word)
		return
	}
	ev := hookEventFor(hook, stdin)
	task := os.Getenv("HARNESS_TASK_ID")
	r := applyHookEvent(task, ev, argv)
	if r.skip {
		return
	}
	timeout := 5 * time.Second
	if hook == "codex" && (ev.Name == "Interrupt" || ev.Name == "SessionEnd") {
		// These events allow at most three seconds for the whole hook process.
		timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := LifecycleSet(ctx, cid(), r.state, r.reportedAt)
	if err != nil {
		recordSent(task, r, protocol.LifecycleSetStatus_NotFound) // unknown outcome: send next time
		fmt.Fprintf(errw, "lifecycle %s: %v\n", protocol.LifecycleWord(r.state), strings.ReplaceAll(err.Error(), "\n", " "))
		return
	}
	recordSent(task, r, resp.Status)
	if resp.Status != protocol.LifecycleSetStatus_Ok && resp.Status != protocol.LifecycleSetStatus_Stale {
		fmt.Fprintf(errw, "lifecycle %s: %s\n", protocol.LifecycleWord(r.state), resp.Status.String())
	}
}

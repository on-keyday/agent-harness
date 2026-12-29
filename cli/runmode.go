package cli

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// checkPrompt refuses a prompt the server would refuse (protocol.PromptMax,
// pillar A spec A-D17) before anything is sent.
func checkPrompt(prompt string) error {
	if len(prompt) > protocol.PromptMax {
		return fmt.Errorf("prompt is %d bytes; the most a session's prompt may hold is %d", len(prompt), protocol.PromptMax)
	}
	return nil
}

// roundTripOpenRequest sends an open-interactive request. With a prompt, the
// prompt rides its own payload stream written after the request (A-D17), so a
// request of any prompt size still fits one datagram; grant conditions ride
// another (grant conditions C6).
func (c *Client) roundTripOpenRequest(ctx context.Context, oi protocol.OpenInteractiveRequest, prompt string, conds []protocol.GrantCondition) (*protocol.TaskControlResponse, error) {
	payloads, build, err := openBodies(oi, prompt, conds)
	if err != nil {
		return nil, err
	}
	if len(payloads) == 0 {
		req, _ := build(nil)
		return c.RoundTripTaskControl(ctx, req)
	}
	res, err := c.TaskControlWithPayloads(ctx, build, payloads)
	if err != nil {
		return nil, err
	}
	if res.Err != nil {
		return nil, res.Err
	}
	return res.Resp, nil
}

// openBodies is an open's body streams and the request that names them: the
// prompt (if any), then the grant conditions (if any), each on its own stream.
// The overrides the conditions belong to are marked here, so a condition that
// matches no --scope-for is refused before anything is sent.
func openBodies(oi protocol.OpenInteractiveRequest, prompt string, conds []protocol.GrantCondition) ([][]byte, func([]uint64) (*protocol.TaskControlRequest, error), error) {
	var payloads [][]byte
	if prompt != "" {
		if err := checkPrompt(prompt); err != nil {
			return nil, nil, err
		}
		body := protocol.PromptBody{}
		body.SetPrompt([]byte(prompt))
		enc, err := body.EncodeCopy(nil)
		if err != nil {
			return nil, nil, fmt.Errorf("encode prompt: %w", err)
		}
		payloads = append(payloads, enc)
	}
	var overrides []protocol.ScopeOverride
	if ov := oi.Grant.Overrides(); ov != nil {
		overrides = *ov
	}
	condBody, overrides, err := grantConditionsBody(overrides, conds)
	if err != nil {
		return nil, nil, err
	}
	if condBody != nil {
		oi.Grant.SetOverrides(overrides)
		payloads = append(payloads, condBody)
	}
	build := func(ids []uint64) (*protocol.TaskControlRequest, error) {
		next := 0
		if prompt != "" {
			oi.SetPromptPresent(true)
			oi.SetPromptStreamId(ids[next])
			next++
		}
		if condBody != nil {
			oi.Grant.PutConditionsStream(ids[next])
		}
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenInteractive}}
		req.SetOpenInteractive(oi)
		return req, nil
	}
	return payloads, build, nil
}

// grantConditionsBody marks the overrides conds belong to and encodes conds
// for their stream; a nil body means there are none to send.
func grantConditionsBody(overrides []protocol.ScopeOverride, conds []protocol.GrantCondition) ([]byte, []protocol.ScopeOverride, error) {
	if len(conds) == 0 {
		return nil, overrides, nil
	}
	marked, err := verb.MarkGrantConditions(overrides, conds)
	if err != nil {
		return nil, nil, err
	}
	var body protocol.GrantConditions
	body.SetConditions(conds)
	enc, err := body.EncodeCopy(nil)
	if err != nil {
		return nil, nil, fmt.Errorf("encode grant conditions: %w", err)
	}
	return enc, marked, nil
}

// runModeStatusError is the text of the open statuses pillar A added; nil for
// any other status, which the caller's own switch answers.
func runModeStatusError(status protocol.OpenInteractiveStatus) error {
	switch status {
	case protocol.OpenInteractiveStatus_DeadlineRequired:
		return fmt.Errorf("interactive deadline_required: a background session must state its deadline (--deadline)")
	case protocol.OpenInteractiveStatus_ProfileRequired:
		return fmt.Errorf("interactive profile_required: a new background session must name its agent (--agent)")
	case protocol.OpenInteractiveStatus_PromptRequired:
		return fmt.Errorf("interactive prompt_required: a background session must carry a prompt (--prompt)")
	case protocol.OpenInteractiveStatus_TurnEndUnsupported:
		return fmt.Errorf("interactive turn_end_unsupported: a stream session reports lifecycle only; use --turn-end lifecycle, any or off")
	case protocol.OpenInteractiveStatus_PromptTooLarge:
		return fmt.Errorf("interactive prompt_too_large: the most a session's prompt may hold is %d bytes", protocol.PromptMax)
	case protocol.OpenInteractiveStatus_BadPrompt:
		return fmt.Errorf("interactive bad_prompt: the prompt stream could not be read")
	case protocol.OpenInteractiveStatus_BadGrantConditions:
		return fmt.Errorf("interactive bad_grant_conditions: the server refused the --grant-condition body")
	case protocol.OpenInteractiveStatus_ConditionsWithoutBackground:
		return fmt.Errorf("interactive conditions_without_background: --deadline/--turn-end/--quiet/--blocked/--queue-timeout belong to a background session; add --background")
	case protocol.OpenInteractiveStatus_WorktreeModeNotPermitted:
		return fmt.Errorf("interactive worktree_mode_not_permitted: choosing a task's worktree mode or skill injection (--worktree / --no-worktree / --inject / --no-inject) needs worktree_mode")
	case protocol.OpenInteractiveStatus_AgentNotPermitted:
		return fmt.Errorf("interactive agent_not_permitted: the agent, one of its args or the prompt is outside your agents: condition (harness-cli whoami shows it)")
	case protocol.OpenInteractiveStatus_ModeChangeWithConversation:
		return fmt.Errorf("interactive mode_change_with_conversation: switching the worktree mode starts the agent in another directory, where it has no conversation to continue; resume without --resume-conversation (TUI R, not r)")
	}
	return nil
}

// sessionModeStatusError turns a session_mode answer into an error; nil for ok.
// The server's message, when it gives one, is the answer.
func sessionModeStatusError(status protocol.SessionModeStatus, serverMsg []byte) error {
	if status == protocol.SessionModeStatus_Ok {
		return nil
	}
	if len(serverMsg) != 0 {
		return fmt.Errorf("session mode %s: %s", EnumWireName(status.String()), serverMsg)
	}
	switch status {
	case protocol.SessionModeStatus_NotFound:
		return fmt.Errorf("session mode not_found: no such task, or it is outside your cancel scope")
	case protocol.SessionModeStatus_NotSession:
		return fmt.Errorf("session mode not_session: the task is a oneshot, or not running")
	case protocol.SessionModeStatus_Queued:
		return fmt.Errorf("session mode queued: the task is queued; cancel it and resume it in the other mode")
	case protocol.SessionModeStatus_DeadlineRequired:
		return fmt.Errorf("session mode deadline_required: a switch to background must state its deadline (--deadline)")
	case protocol.SessionModeStatus_TurnEndUnsupported:
		return fmt.Errorf("session mode turn_end_unsupported: a stream session reports lifecycle only")
	case protocol.SessionModeStatus_SelfSwitchRefused:
		return fmt.Errorf("session mode self_switch_refused: a task may not switch its own run mode")
	case protocol.SessionModeStatus_InternalError:
		return fmt.Errorf("session mode internal_error")
	}
	return fmt.Errorf("session mode error (status=%d)", status)
}

// SessionMode switches a running session task between foreground and
// background (pillar A spec, A-D19). A switch to background needs cond with a
// deadline.
func (c *Client) SessionMode(ctx context.Context, taskIDHex string, background bool, cond *protocol.BackgroundConditions) error {
	tid, err := parseTaskIDHex(taskIDHex)
	if err != nil {
		return err
	}
	sm := protocol.SessionModeRequest{TaskId: tid}
	sm.SetBackground(background)
	if cond != nil {
		sm.SetConditionsPresent(true)
		sm.SetConditions(*cond)
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_SessionMode}}
	req.SetSessionMode(sm)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return err
	}
	r := resp.SessionMode()
	if resp.Kind != protocol.TaskControlKind_SessionMode || r == nil {
		return fmt.Errorf("expected a session_mode response, got kind=%v", resp.Kind)
	}
	return sessionModeStatusError(r.Status, r.ErrorMsg)
}

// RunStr is a task's run-mode facts as one `ls` fragment (A-D14), "" when
// there is nothing to say: run=bg for a background task; while it is queued,
// why it waits (placing = a runner can take it and Tick is about to); while it
// runs, the time left to its deadline (server clock) and the deadline itself
// on the reader's clock (with the date from a day out); once ended, why — every
// task, both modes — and, for a cancel, who did it. A terminal task from
// before end reasons existed reads end=unknown. Shared by the CLI and the TUI.
func RunStr(t *protocol.TaskInfo) string {
	var parts []string
	bg := t.RunMode == protocol.RunMode_Background
	if bg {
		parts = append(parts, "run=bg")
	}
	switch {
	case bg && t.Status == protocol.TaskStatus_Queued:
		parts = append(parts, "wait="+WaitStr(t))
	case bg && t.EndedAt == 0 && t.DeadlineNs != 0:
		left := (time.Duration(t.DeadlineRemainingMs) * time.Millisecond).Round(time.Second)
		layout := "15:04"
		if left >= 24*time.Hour {
			layout = "01-02T15:04"
		}
		until := time.Unix(0, int64(t.DeadlineNs)).Local().Format(layout)
		parts = append(parts, "deadline="+left.String(), "until="+until)
	}
	if t.EndedAt != 0 {
		r := "unknown"
		if t.EndReason != protocol.EndReason_None {
			r = EnumWireName(t.EndReason.String())
		}
		parts = append(parts, "end="+r)
		if t.EndReason == protocol.EndReason_Cancelled {
			switch {
			case t.CancelledByHidden():
				parts = append(parts, "by=hidden")
			case t.CancelledBy.Id == ([16]byte{}):
				parts = append(parts, "by=operator")
			default:
				parts = append(parts, "by="+hex.EncodeToString(t.CancelledBy.Id[:4]))
			}
		}
	}
	return strings.Join(parts, " ")
}

// WaitStr is why a queued background task waits, in the wait reason's schema
// name (placing when a runner can take it and Tick is about to); lacks_root
// adds the runner it names, by the task's own selector — lacks_root:cloud-vm
// — which is left off on a row that carries none (the parent hop), and
// lacks_agent the agent nobody offers: lacks_agent:codex. Shared by
// RunStr and the TUI's Run cell.
func WaitStr(t *protocol.TaskInfo) string {
	switch t.WaitReason {
	case protocol.WaitReason_NoCandidate, protocol.WaitReason_AllBusy, protocol.WaitReason_RunnerDraining:
		return EnumWireName(t.WaitReason.String())
	case protocol.WaitReason_LacksRoot:
		w := EnumWireName(t.WaitReason.String())
		if r := waitRunner(t); r != "" {
			w += ":" + r
		}
		return w
	case protocol.WaitReason_LacksAgent:
		w := EnumWireName(t.WaitReason.String())
		if len(t.AgentProfile) > 0 {
			w += ":" + string(t.AgentProfile)
		}
		return w
	}
	return "placing"
}

// waitRunner is the runner a lacks_root wait names (the task's selector's
// target), "" for any other reason and on a row that carries none.
func waitRunner(t *protocol.TaskInfo) string {
	if sel := t.WaitSelector(); sel != nil {
		return sel.Target()
	}
	return ""
}

// EnumWireName is verb.EnumWireName: a generated enum's Go name as the
// schema spells it (turn_done_quiet).
func EnumWireName(goName string) string { return verb.EnumWireName(goName) }

// RunModeFlags are a session open's run-mode inputs as a front-end collects
// them (pillar A spec A-D15). Apply writes them onto SessionOpts.
type RunModeFlags struct {
	Background, Foreground                 bool
	Prompt                                 string
	Deadline, Quiet, Blocked, QueueTimeout time.Duration
	TurnEnd                                protocol.TurnEndSignal
	// RecordSet: the open says whether its run is recorded (Record), rather
	// than leaving it to the server default (pillar A spec, A-D22). Not a run
	// mode, but carried here because this is the one struct every surface's
	// open goes through, so no surface can drop it.
	RecordSet, Record bool
	// Oneshot: session new --oneshot (A3, A-D29), carried here for the same
	// reason as the record switch.
	Oneshot bool
	// PtySet: the open says whether its child gets a PTY (Pty), rather than
	// leaving it to the mode's default, which the server resolves (A-D33).
	// Carried here for the record switch's reason.
	PtySet, Pty bool
	// WorktreeSet / InjectSet: the open names the task's worktree mode
	// (Worktree) or its skill injection (Inject) rather than leaving them to
	// the recorded mode or the root's (roots-file spec D10). Carried here for
	// the record switch's reason.
	WorktreeSet, Worktree bool
	InjectSet, Inject     bool
}

// Conditions is the background conditions block the flags describe, nil when
// they name none. The server refuses a block on an open that resolves to
// foreground, so a stray --deadline is caught rather than dropped.
func (f RunModeFlags) Conditions() *protocol.BackgroundConditions {
	if f.Deadline == 0 && f.Quiet == 0 && f.Blocked == 0 && f.QueueTimeout == 0 && f.TurnEnd == protocol.TurnEndSignal_Unset {
		return nil
	}
	return &protocol.BackgroundConditions{
		DeadlineMs:     uint64(f.Deadline.Milliseconds()),
		QuietMs:        uint64(f.Quiet.Milliseconds()),
		BlockedMs:      uint64(f.Blocked.Milliseconds()),
		QueueTimeoutMs: uint64(f.QueueTimeout.Milliseconds()),
		TurnEnd:        f.TurnEnd,
	}
}

// Apply sets the run mode, the conditions and the prompt on o. A background
// open — named, or a resume carrying conditions — is detached: it takes no
// seat, and its size rides only the detached block.
func (f RunModeFlags) Apply(o *SessionOpts) {
	o.Prompt = f.Prompt
	if f.Background || f.Foreground {
		o.RunModeSet = true
		o.Background = f.Background
	}
	// Zero is a condition's default, so only the others are named.
	name := func(d time.Duration) *time.Duration {
		if d == 0 {
			return nil
		}
		return &d
	}
	o.Deadline, o.Quiet, o.Blocked, o.QueueTimeout = name(f.Deadline), name(f.Quiet), name(f.Blocked), name(f.QueueTimeout)
	o.TurnEnd = nil
	if f.TurnEnd != protocol.TurnEndSignal_Unset {
		o.TurnEnd = &f.TurnEnd
	}
	if f.Background || o.conditionsNamed() {
		o.Detached = true
	}
	set := func(named, v bool) *bool {
		if !named {
			return nil
		}
		return &v
	}
	o.Record, o.Pty = set(f.RecordSet, f.Record), set(f.PtySet, f.Pty)
	o.Worktree, o.Inject = set(f.WorktreeSet, f.Worktree), set(f.InjectSet, f.Inject)
	if f.Oneshot {
		kind := protocol.TaskKind_Oneshot
		o.Kind = &kind
	}
}

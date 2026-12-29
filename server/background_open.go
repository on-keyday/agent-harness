package server

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// resolveRunMode is the run mode an open asks for (A-D1): the one it names,
// else the task's own on a resume, else foreground.
func (h *TaskHandler) resolveRunMode(req *protocol.OpenInteractiveRequest, resume gate.Permit[gate.ResumeTarget]) protocol.RunMode {
	if req.RunModeSet() {
		if req.Background() {
			return protocol.RunMode_Background
		}
		return protocol.RunMode_Foreground
	}
	if t, ok := taskFor(h, resume); ok {
		return t.RunMode
	}
	return protocol.RunMode_Foreground
}

// backgroundOpen is what openBackground needs from handleOpenInteractive once
// the grant, the resume target and the repo are settled.
type backgroundOpen struct {
	view      gate.RunnerView // the opener's, for what a refusal may name
	req       *protocol.OpenInteractiveRequest
	kind      protocol.TaskKind // resolved kind (exact resume may adopt recorded Oneshot)
	origin    protocol.Caller
	creator   protocol.TaskID
	grant     GrantUpdate
	resumeHex string // "" = a create
	// target is the resume target's permit, which its record is read
	// through; zero on a create.
	target   gate.Permit[gate.ResumeTarget]
	exactRec *TaskEntry
	repo     string
	args     []string
	prompt   string
	record   bool // the open's resolved record switch (A-D22)
	// resume and rec are the permits the resume and the record flag take
	// (resume is nil on a create; rec nil when the run does not record).
	resume gate.ResumeAuth
	rec    gate.RecordAuth
	noPTY  bool // the run's child has no PTY, as resolved (A-D33)
	// layout is the opener's worktree / inject choice (roots-file spec D10),
	// applied when Tick places the run.
	layout *LayoutChoice
}

// openBackground queues a background session task (A-D4): it never chooses a
// runner or takes a slot, so it is never refused for capacity or for no
// runner. Tick places it (A-D12). The refusals that remain are what it cannot
// run without (A-D5, A-D6, A-D7), a turn-end signal its kind cannot report
// (F19), and — only when candidates exist to say so — a profile none offers.
func (h *TaskHandler) openBackground(b backgroundOpen) protocol.OpenInteractiveResponse {
	req := b.req
	refuse := func(st protocol.OpenInteractiveStatus, msg string) protocol.OpenInteractiveResponse {
		r := protocol.OpenInteractiveResponse{Status: st}
		if msg != "" {
			r.SetErrorMsg([]byte(msg))
		}
		return r
	}
	// A resume of a task still running answers that first, before anything
	// about the request's own fields.
	if b.resumeHex != "" {
		if t, ok := taskFor(h, b.target); ok {
			switch t.Status {
			case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed, protocol.TaskStatus_Cancelled:
			default:
				return refuse(protocol.OpenInteractiveStatus_ResumeNotTerminal, "")
			}
		}
	}
	// A background run takes no seat; its size travels only on a detached
	// open (OpenInteractiveRequest's detached block).
	if !req.Detached() {
		return refuse(protocol.OpenInteractiveStatus_DetachRequired, "a background session opens detached")
	}
	if req.X11Enabled() {
		return refuse(protocol.OpenInteractiveStatus_InternalError,
			"x11 forwarding needs a live client to host the tunnel, and a background session has none")
	}
	kind, kindOK := interactiveKind(req)
	if !kindOK {
		return refuse(protocol.OpenInteractiveStatus_KindUnsupported, "kind "+kind.String()+": a session opens as oneshot, interactive or stream")
	}
	if b.exactRec != nil && b.exactRec.Kind == protocol.TaskKind_Oneshot && kind == protocol.TaskKind_Interactive {
		kind = protocol.TaskKind_Oneshot
	}
	profile := string(req.AgentProfile)
	if b.exactRec != nil {
		profile = b.exactRec.AgentProfile
	}
	if profile == "" && b.resumeHex != "" {
		if t, ok := taskFor(h, b.target); ok {
			profile = t.AgentProfile // which agent's conversation the task holds (A-D5)
		}
	}
	wc := req.Conditions()
	if !req.ConditionsPresent() {
		wc = nil
	}
	placed := h.Tasks.placing(b.resumeHex, b.creator)
	if st, msg := h.checkBackgroundRun(kind, profile, wc, b.prompt, b.repo, req.Selector, placed, b.view); st != protocol.OpenInteractiveStatus_Ok {
		return refuse(st, msg)
	}
	if msg, ok := h.pinnedDrainRefusal(b.view, b.repo, req.Selector, placed, profile, kind); ok {
		return refuse(protocol.OpenInteractiveStatus_RunnerDraining, msg)
	}

	cond := ConditionsFromWire(wc).WithDefaults(kind)
	if r, c := req.InitialRows(), req.InitialCols(); r != nil && c != nil {
		cond.Rows, cond.Cols = *r, *c
	}
	run := RunSpec{Mode: protocol.RunMode_Background, Cond: cond, Record: b.record, NoPTY: b.noPTY, Layout: b.layout}

	var taskIDHex string
	if b.resumeHex != "" {
		if _, err := h.Tasks.Resume(b.resume, b.rec, b.resumeHex, b.prompt, b.args, req.Selector, "", b.origin, b.grant, kind, profile,
			b.creator, req.ResumeConversation(), run); err != nil {
			switch {
			case errors.As(err, new(*AgentRefusedError)):
				return refuse(protocol.OpenInteractiveStatus_AgentNotPermitted, err.Error())
			case errors.Is(err, ResumeErrNotFound):
				return refuse(protocol.OpenInteractiveStatus_ResumeNotFound, "")
			case errors.Is(err, ResumeErrCredential):
				return refuse(protocol.OpenInteractiveStatus_ResumeNotFound, credentialResumeRefusal(b.resumeHex))
			case errors.Is(err, ResumeErrNotTerminal):
				return refuse(protocol.OpenInteractiveStatus_ResumeNotTerminal, "")
			case errors.Is(err, ResumeErrModeChangeWithConversation):
				return refuse(protocol.OpenInteractiveStatus_ModeChangeWithConversation, err.Error())
			default:
				return refuse(protocol.OpenInteractiveStatus_InternalError, "")
			}
		}
		taskIDHex = b.resumeHex
	} else {
		created, err := h.Tasks.CreateWithinLimits(b.rec, b.repo, b.prompt, kind, b.origin, b.creator, "", req.Selector,
			req.ExtraArgs.AsStrings(), b.grant.To, profile, run)
		if err != nil {
			return refuse(createRefusalStatus(err), err.Error())
		}
		taskIDHex = created
		h.Tasks.SetResumeConversation(taskIDHex, req.ResumeConversation())
	}
	if h.OnChange != nil {
		// Tick places it now if a runner can take it — after the answer, not
		// before it (the opener is told queued, which it was).
		go h.OnChange()
	}
	resp := protocol.OpenInteractiveResponse{Status: protocol.OpenInteractiveStatus_Ok}
	raw, _ := hex.DecodeString(taskIDHex)
	copy(resp.TaskId.Id[:], raw)
	resp.SetQueued(true)
	resp.SetErrorMsg([]byte(authority.UnrestorableWarning(b.grant.Unrestorable)))
	return resp
}

// checkBackgroundRun is what a background run cannot start without, in the
// order openBackground has always answered them: an agent profile, a deadline
// (wc nil = no conditions block), a prompt, conditions the server can honour
// for the kind, and — only when candidate runners exist to say so — a profile
// none of them offers. `schedule new` and `schedule edit` call it too (S-D12),
// so a schedule is refused for what a background open would be. It reads the
// registry once, for the candidate set; a schedule's own "a candidate must
// exist now" is its caller's check.
//
// t is the task being run, with the id "" when it does not exist yet:
// Candidates' binding rule (bound enrollment, C2). rv is the caller's: it
// decides what a refused agent's message may list.
func (h *TaskHandler) checkBackgroundRun(kind protocol.TaskKind, profile string, wc *protocol.BackgroundConditions, prompt, repo string, sel protocol.RunnerSelector, t placedTask, rv gate.RunnerView) (protocol.OpenInteractiveStatus, string) {
	if profile == "" {
		return protocol.OpenInteractiveStatus_ProfileRequired, "a background open must name its agent"
	}
	if wc == nil || wc.DeadlineMs == 0 {
		return protocol.OpenInteractiveStatus_DeadlineRequired, "a background open must state its deadline"
	}
	if prompt == "" {
		return protocol.OpenInteractiveStatus_PromptRequired, "a background open must carry a prompt"
	}
	switch p, msg := checkConditions(wc, kind); p {
	case condBadDuration:
		return protocol.OpenInteractiveStatus_DeadlineRequired, msg
	case condBadTurnEnd:
		return protocol.OpenInteractiveStatus_TurnEndUnsupported, msg
	}
	if ok, cands := h.profileOffered(repo, sel, t, profile); !ok {
		return protocol.OpenInteractiveStatus_ProfileUnavailable, profileUnavailableText(rv, profile, repo, cands)
	}
	return protocol.OpenInteractiveStatus_Ok, ""
}

// profileOffered is false when runners serving repo under sel are connected
// and none advertises profile, a drained one counted: what it offers is not
// why it takes nothing. With none connected it is true: the run queues
// and waits for one (no_candidate), as any background run does. A background
// open, a schedule and an issue decision check the same way. Also returned: the
// runners it looked at.
func (h *TaskHandler) profileOffered(repo string, sel protocol.RunnerSelector, t placedTask, profile string) (bool, []RunnerEntry) {
	if h.Registry == nil {
		return true, nil
	}
	cands := append(h.Registry.Candidates(repo, sel, t), h.Registry.DrainedCandidates(repo, sel, t, "")...)
	return len(cands) == 0 || advertised(cands, profile), cands
}

func advertised(cands []RunnerEntry, profile string) bool {
	return slices.ContainsFunc(cands, func(c RunnerEntry) bool { return c.HasProfile(profile) })
}

// profileUnavailableText is why a start naming profile is refused when cands,
// the runners this start could go to (serving repo, and picked by its host or
// runner if it names one), are connected and none advertises it: the agent,
// the repo, and the agents they do offer when rv shows every one of them (the
// agents of some would read as all of them). An agent removed from a runner's
// agents file is refused with this.
func profileUnavailableText(rv gate.RunnerView, profile, repo string, cands []RunnerEntry) string {
	msg := fmt.Sprintf("agent profile %q is advertised by no runner this start can use in repo %q", profile, repo)
	if len(cands) == 0 || !showsEach(rv, cands) {
		return msg
	}
	var offered []string
	for _, c := range cands {
		for _, n := range c.AgentProfiles {
			if !slices.Contains(offered, n) {
				offered = append(offered, n)
			}
		}
	}
	list := strings.Join(offered, ", ")
	if len(list) > maxOfferedText { // the answer is one datagram
		list = strings.ToValidUTF8(list[:maxOfferedText], "") + "…"
	}
	if list == "" {
		return msg
	}
	return msg + " (they offer: " + list + ")"
}

const maxOfferedText = 400

// readOpenPrompt reads an open's prompt from the client's payload stream
// (A-D17), capped at protocol.PromptMax. On failure it returns the status and
// message to answer with; the stream is cancelled on an oversize body.
func readOpenPrompt(conn ConnHandle, id uint64) (string, protocol.OpenInteractiveStatus, string) {
	raw, err := readAgentPayloadStream(conn, id, protocol.PromptMax+4) // +4: PromptBody's length prefix
	if errors.Is(err, errPayloadTooLarge) {
		return "", protocol.OpenInteractiveStatus_PromptTooLarge, fmt.Sprintf("prompt exceeds %d bytes", protocol.PromptMax)
	}
	if err != nil {
		return "", protocol.OpenInteractiveStatus_BadPrompt, "prompt stream: " + err.Error()
	}
	var body protocol.PromptBody
	if err := body.DecodeExact(raw); err != nil {
		return "", protocol.OpenInteractiveStatus_BadPrompt, "prompt body: " + err.Error()
	}
	if len(body.Prompt) > protocol.PromptMax {
		return "", protocol.OpenInteractiveStatus_PromptTooLarge, fmt.Sprintf("prompt exceeds %d bytes", protocol.PromptMax)
	}
	return string(body.Prompt), protocol.OpenInteractiveStatus_Ok, ""
}

// waitReasonFor is why a queued background task waits (A-D14), computed when
// a listing is built from the same Candidates call Tick uses: the runners the
// selector names are connected and none has the repo as a root (lacks_root),
// runners that have it are connected and none offers the task's agent
// (lacks_agent), one that could take it is drained and no other could
// (runner_draining), no connected runner has the repo as a root and matches the
// selector (no_candidate), or such runners exist and none has a free slot
// (all_busy). None for anything else — and for a queued task a runner could
// take now, which Tick is about to place — and for a caller whose runner view
// does not show every runner the reason rests on, which is told nothing about
// it (runner-view spec D6, runner-view condition spec V8). no_candidate rests
// on none and is told to any holder: it is what an open answers everyone, and
// what a caller not shown the runners is told in place of lacks_agent.
func (h *TaskHandler) waitReasonFor(rv gate.RunnerView, t TaskEntry) protocol.WaitReason {
	if rv.None() || t.Status != protocol.TaskStatus_Queued || t.RunMode != protocol.RunMode_Background || h.Registry == nil {
		return protocol.WaitReason_None
	}
	cands := h.Registry.Candidates(t.RepoPath, t.Selector, placedOf(t))
	every := append(slices.Clone(cands), h.Registry.DrainedCandidates(t.RepoPath, t.Selector, placedOf(t), "")...)
	if len(every) == 0 {
		if picked := h.runnersLackingRoot(t.Selector, placedOf(t)); len(picked) > 0 {
			if !showsEach(rv, picked) {
				return protocol.WaitReason_None
			}
			return protocol.WaitReason_LacksRoot
		}
	}
	var matching []RunnerEntry
	for _, c := range cands {
		if t.AgentProfile != "" && !c.HasProfile(t.AgentProfile) {
			continue
		}
		if t.Kind == protocol.TaskKind_Oneshot && !c.OneshotSessions {
			continue
		}
		matching = append(matching, c)
		if c.Status() == protocol.RunnerStatus_Idle && !h.Registry.displaced(c.ID) {
			return protocol.WaitReason_None
		}
	}
	if len(matching) == 0 {
		drained := runsKind(h.Registry.DrainedCandidates(t.RepoPath, t.Selector, placedOf(t), t.AgentProfile), t.Kind == protocol.TaskKind_Oneshot)
		if len(drained) > 0 {
			if !showsEach(rv, drained) {
				return protocol.WaitReason_None
			}
			return protocol.WaitReason_RunnerDraining
		}
		// Which of the two it was: the agent is offered by none of them, or
		// the ones that offer it cannot run the kind.
		if len(every) > 0 && t.AgentProfile != "" && !advertised(every, t.AgentProfile) && showsEach(rv, every) {
			return protocol.WaitReason_LacksAgent
		}
		return protocol.WaitReason_NoCandidate
	}
	if !showsEach(rv, matching) {
		return protocol.WaitReason_None
	}
	return protocol.WaitReason_AllBusy
}

// runnersLackingRoot is, for a selector that names runners, the connected
// runners it picks that would take t, regardless of their roots. Asked
// only once Candidates found none for the repo, so a non-empty answer means
// every runner the caller pointed at lacks it as a root (G9: a root must BE
// the repo). Nil for the any selector: there no runner was named, and "no
// connected runner serves the repo" already says everything.
func (h *TaskHandler) runnersLackingRoot(sel protocol.RunnerSelector, t placedTask) []RunnerEntry {
	if sel.Kind == protocol.RunnerSelectorKind_Any {
		return nil
	}
	return h.Registry.Selected(sel, t)
}

// setWaitReason writes a listing row's wait reason and, with lacks_root, the
// selector that reason names, which the encoder requires beside it. sel is
// the zero (any) selector on a row that carries no stored field (parentRow).
func setWaitReason(info *protocol.TaskInfo, w protocol.WaitReason, sel protocol.RunnerSelector) {
	info.WaitReason = w
	info.SetWaitSelector(sel) // a no-op unless w is lacks_root
}

type condProblem int

const (
	condOK condProblem = iota
	condBadDuration
	condBadTurnEnd
)

// maxConditionMs bounds every *_ms condition: 100 years, far above any real
// run and far below where milliseconds overflow time.Duration (~292 years) —
// past it a deadline wraps to zero (no deadline at all) or to microseconds.
const maxConditionMs = 100 * 365 * 24 * 3600 * 1000

// checkConditions refuses a conditions block the server cannot honour: a
// duration out of range, a turn-end value the schema does not define, or a
// leg the kind cannot report (F19).
func checkConditions(wc *protocol.BackgroundConditions, kind protocol.TaskKind) (condProblem, string) {
	for name, v := range map[string]uint64{"deadline_ms": wc.DeadlineMs, "quiet_ms": wc.QuietMs, "blocked_ms": wc.BlockedMs, "queue_timeout_ms": wc.QueueTimeoutMs} {
		if v > maxConditionMs {
			return condBadDuration, fmt.Sprintf("%s %d is out of range (at most %d)", name, v, uint64(maxConditionMs))
		}
	}
	if wc.TurnEnd > protocol.TurnEndSignal_Any {
		return condBadTurnEnd, fmt.Sprintf("turn end %d is not defined", wc.TurnEnd)
	}
	if kind == protocol.TaskKind_Stream && (wc.TurnEnd == protocol.TurnEndSignal_Quiet || wc.TurnEnd == protocol.TurnEndSignal_Program) {
		return condBadTurnEnd, fmt.Sprintf("turn end %v is not available on a stream session: it reports lifecycle only", wc.TurnEnd)
	}
	return condOK, ""
}
